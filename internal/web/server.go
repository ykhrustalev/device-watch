package web

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/ykhrustalev/device-watch/internal/config"
	"github.com/ykhrustalev/device-watch/internal/store"
	"github.com/ykhrustalev/device-watch/internal/watcher"
)

//go:embed static/*
var staticFiles embed.FS

type Server struct {
	cfg               *config.Config
	store             *store.Store
	watcher           *watcher.Watcher
	deviceOrder       []string
	deviceLabels      map[string]map[string]string
	deviceOwners      map[string]string
	deviceOwnerLabels map[string]map[string]string
	deviceSupporting  map[string]bool
	mux               *http.ServeMux
	nowFn             func() time.Time
}

type DeviceStatusDTO struct {
	ID               string                  `json:"id"`
	Name             string                  `json:"name"`
	Labels           map[string]string       `json:"labels,omitempty"`
	Owner            string                  `json:"owner,omitempty"`
	OwnerLabels      map[string]string       `json:"owner_labels,omitempty"`
	Device           string                  `json:"device"`
	MAC              string                  `json:"mac,omitempty"`
	LANIP            string                  `json:"lan_ip,omitempty"`
	TailscaleIP      string                  `json:"tailscale_ip,omitempty"`
	Supporting       bool                    `json:"supporting,omitempty"`
	Online           bool                    `json:"online"`
	LANOnline        bool                    `json:"lan_online"`
	TailscaleOnline  bool                    `json:"tailscale_online"`
	Since            *time.Time              `json:"since"`
	LastSeen         *time.Time              `json:"last_seen"`
	FirstOnlineToday *time.Time              `json:"first_online_today,omitempty"`
	DurationSec      *int64                  `json:"duration_sec"`
	TodayOnlineSec   int64                   `json:"today_online_sec"`
	Timeline24h      []store.TimelineSegment `json:"timeline_24h"`
	Daily7d          []store.DailyTotal      `json:"daily_7d"`
	Events           []store.EventRow        `json:"events"`
}

type StatusResponse struct {
	UpdatedAt       time.Time         `json:"updated_at"`
	LastPollAt      *time.Time        `json:"last_poll_at,omitempty"`
	LastPollError   string            `json:"last_poll_error,omitempty"`
	PollIntervalSec int               `json:"poll_interval_sec"`
	Interface       string            `json:"interface,omitempty"`
	Timezone        string            `json:"timezone"`
	WindowStart     time.Time         `json:"window_start"`
	Devices         []DeviceStatusDTO `json:"devices"`
}

type HistoryResponse struct {
	DeviceID string             `json:"device_id"`
	Days     int                `json:"days"`
	Timezone string             `json:"timezone"`
	Daily    []store.DailyTotal `json:"daily"`
	Events   []store.EventRow   `json:"events"`
}

func NewServer(cfg *config.Config, st *store.Store, w *watcher.Watcher) (*Server, error) {
	order := make([]string, len(cfg.Devices))
	labels := make(map[string]map[string]string, len(cfg.Devices))
	owners := make(map[string]string, len(cfg.Devices))
	ownerLabels := make(map[string]map[string]string, len(cfg.Devices))
	supporting := make(map[string]bool, len(cfg.Devices))
	for i, d := range cfg.Devices {
		order[i] = d.ID
		if len(d.Labels) > 0 {
			cp := make(map[string]string, len(d.Labels))
			for k, v := range d.Labels {
				cp[k] = v
			}
			labels[d.ID] = cp
		}
		if d.Owner != "" {
			owners[d.ID] = d.Owner
		}
		if len(d.OwnerLabels) > 0 {
			cp := make(map[string]string, len(d.OwnerLabels))
			for k, v := range d.OwnerLabels {
				cp[k] = v
			}
			ownerLabels[d.ID] = cp
		}
		if d.Supporting {
			supporting[d.ID] = true
		}
	}
	s := &Server{
		cfg:               cfg,
		store:             st,
		watcher:           w,
		deviceOrder:       order,
		deviceLabels:      labels,
		deviceOwners:      owners,
		deviceOwnerLabels: ownerLabels,
		deviceSupporting:  supporting,
		mux:               http.NewServeMux(),
		nowFn:             func() time.Time { return time.Now().UTC() },
	}

	sub, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, err
	}
	fileServer := http.FileServer(http.FS(sub))

	s.mux.HandleFunc("/healthz", s.handleHealth)
	s.mux.HandleFunc("/api/status", s.handleStatus)
	s.mux.HandleFunc("/api/history", s.handleHistory)
	s.mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.webmanifest":
			w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
		case "/apple-touch-icon.png", "/icon-192.png", "/icon-512.png", "/favicon.svg":
			w.Header().Set("Cache-Control", "no-cache")
		default:
			w.Header().Set("Cache-Control", "no-store")
		}
		fileServer.ServeHTTP(w, r)
	}))

	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	rows, err := s.store.ListDevices(s.deviceOrder)
	if err != nil {
		http.Error(w, "db error", http.StatusInternalServerError)
		return
	}

	winStart := now.Add(-24 * time.Hour)
	nowLocal := now.In(s.cfg.Location)
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, s.cfg.Location)
	sevenDaysAgo := todayStart.AddDate(0, 0, -6).UTC()
	fetchSince := sevenDaysAgo
	if winStart.Before(fetchSince) {
		fetchSince = winStart
	}

	dtos := make([]DeviceStatusDTO, 0, len(rows))
	for _, row := range rows {
		events, err := s.store.EventsSince(row.ID, fetchSince)
		if err != nil {
			http.Error(w, "db error", http.StatusInternalServerError)
			return
		}
		recent, err := s.store.RecentEvents(row.ID, 20)
		if err != nil {
			http.Error(w, "db error", http.StatusInternalServerError)
			return
		}

		timeline := store.BuildSegments(events, row.Online, winStart, now)
		daily7 := store.ComputeDailyTotals(events, row.Online, now, s.cfg.Location, 7)
		firstOnlineToday := store.FirstOnlineSince(events, row.Online, todayStart.UTC(), now)
		var todaySec int64
		if len(daily7) > 0 {
			todaySec = daily7[len(daily7)-1].OnlineSec
		}

		var durSec *int64
		if row.StateSince != nil {
			sec := int64(now.Sub(*row.StateSince).Seconds())
			if sec < 0 {
				sec = 0
			}
			durSec = &sec
		}

		dtos = append(dtos, DeviceStatusDTO{
			ID:               row.ID,
			Name:             row.Name,
			Labels:           s.deviceLabels[row.ID],
			Owner:            s.deviceOwners[row.ID],
			OwnerLabels:      s.deviceOwnerLabels[row.ID],
			Device:           row.Device,
			MAC:              row.MAC,
			LANIP:            row.LastIP,
			TailscaleIP:      row.TailscaleIP,
			Supporting:       s.deviceSupporting[row.ID],
			Online:           row.Online,
			LANOnline:        row.LANOnline,
			TailscaleOnline:  row.TailscaleOnline,
			Since:            row.StateSince,
			LastSeen:         row.LastSeen,
			FirstOnlineToday: firstOnlineToday,
			DurationSec:      durSec,
			TodayOnlineSec:   todaySec,
			Timeline24h:      timeline,
			Daily7d:          daily7,
			Events:           recent,
		})
	}

	sortDeviceStatuses(dtos)

	resp := StatusResponse{
		UpdatedAt:       now,
		PollIntervalSec: s.cfg.PollIntervalSec,
		Interface:       s.cfg.Interface,
		Timezone:        s.cfg.Timezone,
		WindowStart:     winStart,
		Devices:         dtos,
	}
	if s.watcher != nil {
		lastAt, lastErr := s.watcher.LastPollInfo()
		if !lastAt.IsZero() {
			resp.LastPollAt = &lastAt
		}
		resp.LastPollError = lastErr
	}

	writeJSON(w, resp)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	devID := r.URL.Query().Get("device")
	if devID == "" {
		http.Error(w, "missing device query param", http.StatusBadRequest)
		return
	}
	days := 30
	if raw := r.URL.Query().Get("days"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 365 {
			days = n
		}
	}

	row, err := s.store.GetDevice(devID)
	if err != nil {
		http.Error(w, "device not found", http.StatusNotFound)
		return
	}

	now := s.nowFn()
	nowLocal := now.In(s.cfg.Location)
	since := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, s.cfg.Location).AddDate(0, 0, -(days - 1)).UTC()

	events, err := s.store.EventsSince(row.ID, since)
	if err != nil {
		http.Error(w, "db error", http.StatusInternalServerError)
		return
	}
	daily := store.ComputeDailyTotals(events, row.Online, now, s.cfg.Location, days)

	// Return newest-first events for the requested window.
	recent := make([]store.EventRow, 0, len(events))
	for i := len(events) - 1; i >= 0; i-- {
		if !events[i].TS.Before(since) {
			recent = append(recent, events[i])
		}
	}

	writeJSON(w, HistoryResponse{
		DeviceID: row.ID,
		Days:     days,
		Timezone: s.cfg.Timezone,
		Daily:    daily,
		Events:   recent,
	})
}

func sortDeviceStatuses(dtos []DeviceStatusDTO) {
	sort.SliceStable(dtos, func(i, j int) bool {
		a, b := dtos[i], dtos[j]
		if a.Supporting != b.Supporting {
			return !a.Supporting
		}
		if a.Online != b.Online {
			return a.Online
		}
		if cmp := compareTimeDesc(a.LastSeen, b.LastSeen); cmp != 0 {
			return cmp < 0
		}
		if cmp := compareTimeDesc(a.Since, b.Since); cmp != 0 {
			return cmp < 0
		}
		return false
	})
}

func compareTimeDesc(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	case a.After(*b):
		return -1
	case b.After(*a):
		return 1
	default:
		return 0
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
