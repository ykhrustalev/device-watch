package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"github.com/ykhrustalev/device-watch/internal/config"
)

type Store struct {
	db *sql.DB
}

type DeviceRow struct {
	ID              string
	Name            string
	Device          string
	MAC             string
	ConfiguredIP    string
	LastIP          string
	TailscaleIP     string
	Online          bool
	LANOnline       bool
	TailscaleOnline bool
	StateSince      *time.Time
	LastSeen        *time.Time
	MissCount       int
	UpdatedAt       time.Time
}

type EventRow struct {
	ID       int64     `json:"id"`
	DeviceID string    `json:"device_id,omitempty"`
	State    string    `json:"state"`
	Source   string    `json:"source"`
	IP       string    `json:"ip,omitempty"`
	TS       time.Time `json:"ts"`
}

type TimelineSegment struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Online bool      `json:"online"`
}

type DailyTotal struct {
	Date      string `json:"date"`
	OnlineSec int64  `json:"online_sec"`
}

func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA foreign_keys = ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("pragma %q: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS devices (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	device TEXT NOT NULL DEFAULT '',
	mac TEXT NOT NULL DEFAULT '',
	configured_ip TEXT NOT NULL DEFAULT '',
	last_ip TEXT NOT NULL DEFAULT '',
	tailscale_ip TEXT NOT NULL DEFAULT '',
	online INTEGER NOT NULL DEFAULT 0,
	lan_online INTEGER NOT NULL DEFAULT 0,
	tailscale_online INTEGER NOT NULL DEFAULT 0,
	state_since TEXT,
	last_seen TEXT,
	miss_count INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	state TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	ip TEXT NOT NULL DEFAULT '',
	ts TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_events_device_ts ON events(device_id, ts);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate sqlite: %w", err)
	}
	return nil
}

func (s *Store) SyncConfigDevices(devices []config.DeviceConfig, now time.Time) error {
	nowStr := now.UTC().Format(time.RFC3339Nano)
	for _, d := range devices {
		_, err := s.db.Exec(`
			INSERT INTO devices (id, name, device, mac, configured_ip, last_ip, tailscale_ip, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				name = excluded.name,
				device = excluded.device,
				mac = excluded.mac,
				configured_ip = excluded.configured_ip,
				tailscale_ip = excluded.tailscale_ip,
				last_ip = CASE WHEN devices.last_ip = '' THEN excluded.last_ip ELSE devices.last_ip END
		`, d.ID, d.Name, d.Device, d.MAC, d.IP, d.IP, d.TailscaleIP, nowStr)
		if err != nil {
			return fmt.Errorf("sync device %q: %w", d.ID, err)
		}
	}
	return nil
}

func (s *Store) GetDevice(id string) (*DeviceRow, error) {
	row := s.db.QueryRow(`
		SELECT id, name, device, mac, configured_ip, last_ip, tailscale_ip,
		       online, lan_online, tailscale_online, state_since, last_seen, miss_count, updated_at
		FROM devices WHERE id = ?
	`, id)
	return scanDevice(row)
}

func (s *Store) ListDevices(order []string) ([]DeviceRow, error) {
	rows, err := s.db.Query(`
		SELECT id, name, device, mac, configured_ip, last_ip, tailscale_ip,
		       online, lan_online, tailscale_online, state_since, last_seen, miss_count, updated_at
		FROM devices
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byID := make(map[string]DeviceRow)
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		byID[d.ID] = *d
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]DeviceRow, 0, len(order))
	for _, id := range order {
		if d, ok := byID[id]; ok {
			out = append(out, d)
		}
	}
	return out, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanDevice(sc scanner) (*DeviceRow, error) {
	var d DeviceRow
	var online, lanOnline, tsOnline int
	var stateSince, lastSeen sql.NullString
	var updatedAt string
	if err := sc.Scan(
		&d.ID, &d.Name, &d.Device, &d.MAC, &d.ConfiguredIP, &d.LastIP, &d.TailscaleIP,
		&online, &lanOnline, &tsOnline, &stateSince, &lastSeen, &d.MissCount, &updatedAt,
	); err != nil {
		return nil, err
	}
	d.Online = online != 0
	d.LANOnline = lanOnline != 0
	d.TailscaleOnline = tsOnline != 0
	if stateSince.Valid && stateSince.String != "" {
		if t, err := time.Parse(time.RFC3339Nano, stateSince.String); err == nil {
			d.StateSince = &t
		}
	}
	if lastSeen.Valid && lastSeen.String != "" {
		if t, err := time.Parse(time.RFC3339Nano, lastSeen.String); err == nil {
			d.LastSeen = &t
		}
	}
	if t, err := time.Parse(time.RFC3339Nano, updatedAt); err == nil {
		d.UpdatedAt = t
	}
	return &d, nil
}

func (s *Store) UpdateDeviceState(d DeviceRow, recordEvent bool, source string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var stateSince, lastSeen any
	if d.StateSince != nil {
		stateSince = d.StateSince.UTC().Format(time.RFC3339Nano)
	}
	if d.LastSeen != nil {
		lastSeen = d.LastSeen.UTC().Format(time.RFC3339Nano)
	}
	updatedAt := d.UpdatedAt.UTC().Format(time.RFC3339Nano)

	_, err = tx.Exec(`
		UPDATE devices SET
			last_ip = ?,
			online = ?,
			lan_online = ?,
			tailscale_online = ?,
			state_since = ?,
			last_seen = ?,
			miss_count = ?,
			updated_at = ?
		WHERE id = ?
	`, d.LastIP, boolToInt(d.Online), boolToInt(d.LANOnline), boolToInt(d.TailscaleOnline),
		stateSince, lastSeen, d.MissCount, updatedAt, d.ID)
	if err != nil {
		return err
	}

	if recordEvent {
		state := "offline"
		if d.Online {
			state = "online"
		}
		_, err = tx.Exec(`
			INSERT INTO events (device_id, state, source, ip, ts)
			VALUES (?, ?, ?, ?, ?)
		`, d.ID, state, source, d.LastIP, updatedAt)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) EventsSince(deviceID string, since time.Time) ([]EventRow, error) {
	// Fetch the last event strictly before `since` (to know initial state at boundary)
	// plus all events at or after `since`.
	var out []EventRow
	var prev EventRow
	var prevTS string
	err := s.db.QueryRow(`
		SELECT id, device_id, state, source, ip, ts
		FROM events
		WHERE device_id = ? AND ts < ?
		ORDER BY ts DESC, id DESC
		LIMIT 1
	`, deviceID, since.UTC().Format(time.RFC3339Nano)).Scan(
		&prev.ID, &prev.DeviceID, &prev.State, &prev.Source, &prev.IP, &prevTS,
	)
	if err == nil {
		if t, parseErr := time.Parse(time.RFC3339Nano, prevTS); parseErr == nil {
			prev.TS = t
			out = append(out, prev)
		}
	} else if err != sql.ErrNoRows {
		return nil, err
	}

	rows, err := s.db.Query(`
		SELECT id, device_id, state, source, ip, ts
		FROM events
		WHERE device_id = ? AND ts >= ?
		ORDER BY ts ASC, id ASC
	`, deviceID, since.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var e EventRow
		var tsStr string
		if err := rows.Scan(&e.ID, &e.DeviceID, &e.State, &e.Source, &e.IP, &tsStr); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339Nano, tsStr); err == nil {
			e.TS = t
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) RecentEvents(deviceID string, limit int) ([]EventRow, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT id, device_id, state, source, ip, ts
		FROM events
		WHERE device_id = ?
		ORDER BY ts DESC, id DESC
		LIMIT ?
	`, deviceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []EventRow
	for rows.Next() {
		var e EventRow
		var tsStr string
		if err := rows.Scan(&e.ID, &e.DeviceID, &e.State, &e.Source, &e.IP, &tsStr); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339Nano, tsStr); err == nil {
			e.TS = t
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// BuildSegments builds contiguous online/offline segments covering [winStart, now].
func BuildSegments(events []EventRow, currentOnline bool, winStart, now time.Time) []TimelineSegment {
	if !now.After(winStart) {
		return nil
	}
	var before *EventRow
	var inside []EventRow
	for i := range events {
		e := events[i]
		if !e.TS.After(winStart) {
			ev := e
			before = &ev
		} else if !e.TS.After(now) {
			inside = append(inside, e)
		}
	}

	var curOnline bool
	if before != nil {
		curOnline = before.State == "online"
	} else if len(inside) > 0 {
		// Before the first ever recorded event, assume opposite of the first transition
		// unless it's the initial recording. Actually assume offline before tracking began.
		curOnline = false
	} else {
		curOnline = currentOnline
	}

	var segs []TimelineSegment
	cursor := winStart
	for _, ev := range inside {
		if ev.TS.After(cursor) {
			segs = append(segs, TimelineSegment{
				Start:  cursor,
				End:    ev.TS,
				Online: curOnline,
			})
		}
		cursor = ev.TS
		curOnline = ev.State == "online"
	}
	if now.After(cursor) {
		segs = append(segs, TimelineSegment{
			Start:  cursor,
			End:    now,
			Online: currentOnline,
		})
	}
	return mergeAdjacentSegments(segs)
}

func mergeAdjacentSegments(segs []TimelineSegment) []TimelineSegment {
	if len(segs) <= 1 {
		return segs
	}
	out := make([]TimelineSegment, 0, len(segs))
	out = append(out, segs[0])
	for _, seg := range segs[1:] {
		last := &out[len(out)-1]
		if last.Online == seg.Online && last.End.Equal(seg.Start) {
			last.End = seg.End
		} else {
			out = append(out, seg)
		}
	}
	return out
}

// FirstOnlineSince returns the earliest timestamp within [winStart, now] when the
// device was online, or nil if it was never online during that window.
func FirstOnlineSince(events []EventRow, currentOnline bool, winStart, now time.Time) *time.Time {
	for _, seg := range BuildSegments(events, currentOnline, winStart, now) {
		if seg.Online {
			t := seg.Start
			return &t
		}
	}
	return nil
}

// ComputeDailyTotals calculates online seconds for each of the last `days` local
// calendar days (oldest to newest, ending with today in loc).
func ComputeDailyTotals(events []EventRow, currentOnline bool, now time.Time, loc *time.Location, days int) []DailyTotal {
	if days <= 0 {
		return nil
	}
	nowLocal := now.In(loc)
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	firstDayStart := todayStart.AddDate(0, 0, -(days - 1))

	segs := BuildSegments(events, currentOnline, firstDayStart.UTC(), now.UTC())

	totals := make([]DailyTotal, days)
	for i := 0; i < days; i++ {
		dayStart := firstDayStart.AddDate(0, 0, i)
		dayEnd := dayStart.AddDate(0, 0, 1)
		if dayEnd.After(nowLocal) {
			dayEnd = nowLocal
		}
		dsUTC := dayStart.UTC()
		deUTC := dayEnd.UTC()
		var sec float64
		for _, seg := range segs {
			if !seg.Online {
				continue
			}
			ovS := seg.Start
			if dsUTC.After(ovS) {
				ovS = dsUTC
			}
			ovE := seg.End
			if deUTC.Before(ovE) {
				ovE = deUTC
			}
			if ovE.After(ovS) {
				sec += ovE.Sub(ovS).Seconds()
			}
		}
		totals[i] = DailyTotal{
			Date:      dayStart.Format("2006-01-02"),
			OnlineSec: int64(sec + 0.5),
		}
	}
	return totals
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
