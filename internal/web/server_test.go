package web

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ykhrustalev/device-watch/internal/config"
	"github.com/ykhrustalev/device-watch/internal/store"
)

func TestStatusAndHistoryAPI(t *testing.T) {
	cfg := &config.Config{
		Timezone:        "America/New_York",
		PollIntervalSec: 30,
		Devices: []config.DeviceConfig{{
			ID:          "aleksandr",
			Name:        "Windows Laptop",
			Labels:      map[string]string{"RU": "Ноутбук Windows"},
			Owner:       "aleksandr",
			OwnerLabels: map[string]string{"EN": "Aleksandr", "RU": "Александр"},
			MAC:         "d8:b3:2f:71:37:c5",
			IP:          "10.129.64.10",
			TailscaleIP: "100.64.0.13",
		}, {
			ID:     "chromebook",
			Name:   "Chromebook",
			Device: "Chromebook",
			MAC:    "aa:bb:cc:dd:ee:01",
		}},
	}
	if err := cfg.ApplyDefaultsAndValidate(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Date(2027, 1, 1, 16, 0, 0, 0, time.UTC)
	_ = st.SyncConfigDevices(cfg.Devices, now)

	// Record an earlier online session today for aleksandr (13:30 UTC -> 14:30 UTC) and back online at 15:15 UTC.
	d, err := st.GetDevice("aleksandr")
	if err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2027, 1, 1, 13, 30, 0, 0, time.UTC)
	d.Online, d.LANOnline, d.StateSince, d.LastSeen, d.UpdatedAt = true, true, &t1, &t1, t1
	if err := st.UpdateDeviceState(*d, true, "lan"); err != nil {
		t.Fatal(err)
	}
	t2 := time.Date(2027, 1, 1, 14, 30, 0, 0, time.UTC)
	d.Online, d.LANOnline, d.StateSince, d.UpdatedAt = false, false, &t2, t2
	if err := st.UpdateDeviceState(*d, true, "none"); err != nil {
		t.Fatal(err)
	}
	t3 := time.Date(2027, 1, 1, 15, 15, 0, 0, time.UTC)
	d.Online, d.LANOnline, d.StateSince, d.LastSeen, d.UpdatedAt = true, true, &t3, &t3, t3
	if err := st.UpdateDeviceState(*d, true, "lan+tailscale"); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(cfg, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.nowFn = func() time.Time { return now }

	// /api/status
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status HTTP %d", rr.Code)
	}
	var resp StatusResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Devices) != 2 || resp.Devices[0].ID != "aleksandr" || resp.Devices[1].ID != "chromebook" {
		t.Fatalf("unexpected devices: %+v", resp.Devices)
	}
	if resp.Devices[0].FirstOnlineToday == nil || !resp.Devices[0].FirstOnlineToday.Equal(t1) {
		t.Fatalf("want aleksandr first_online_today=%v, got %v", t1, resp.Devices[0].FirstOnlineToday)
	}
	if resp.Devices[0].Since == nil || !resp.Devices[0].Since.Equal(t3) {
		t.Fatalf("want aleksandr since=%v, got %v", t3, resp.Devices[0].Since)
	}
	if resp.Devices[0].Labels["ru"] != "Ноутбук Windows" {
		t.Fatalf("want aleksandr labels.ru=Ноутбук Windows, got %+v", resp.Devices[0].Labels)
	}
	if resp.Devices[0].Owner != "aleksandr" || resp.Devices[0].OwnerLabels["ru"] != "Александр" || resp.Devices[0].OwnerLabels["en"] != "Aleksandr" {
		t.Fatalf("unexpected aleksandr owner fields: owner=%q owner_labels=%+v", resp.Devices[0].Owner, resp.Devices[0].OwnerLabels)
	}
	if len(resp.Devices[1].Labels) != 0 || resp.Devices[1].Owner != "" || len(resp.Devices[1].OwnerLabels) != 0 {
		t.Fatalf("expected empty labels/owner for chromebook, got %+v", resp.Devices[1])
	}
	if resp.Devices[1].TailscaleIP != "" || resp.Devices[1].LANIP != "" || resp.Devices[1].MAC != "aa:bb:cc:dd:ee:01" || resp.Devices[1].FirstOnlineToday != nil {
		t.Fatalf("unexpected MAC-only device DTO: %+v", resp.Devices[1])
	}

	// /api/history?device=aleksandr&days=14
	rrHist := httptest.NewRecorder()
	srv.ServeHTTP(rrHist, httptest.NewRequest(http.MethodGet, "/api/history?device=aleksandr&days=14", nil))
	if rrHist.Code != http.StatusOK {
		t.Fatalf("history HTTP %d", rrHist.Code)
	}
	var histResp HistoryResponse
	if err := json.Unmarshal(rrHist.Body.Bytes(), &histResp); err != nil {
		t.Fatalf("unmarshal history: %v", err)
	}
	if histResp.DeviceID != "aleksandr" || histResp.Days != 14 || len(histResp.Events) != 3 {
		t.Fatalf("unexpected history response: %+v", histResp)
	}

	// /healthz
	rr2 := httptest.NewRecorder()
	srv.ServeHTTP(rr2, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rr2.Code != http.StatusOK {
		t.Fatalf("healthz HTTP %d", rr2.Code)
	}

	// /
	rr3 := httptest.NewRecorder()
	srv.ServeHTTP(rr3, httptest.NewRequest(http.MethodGet, "/", nil))
	if rr3.Code != http.StatusOK || rr3.Body.Len() == 0 {
		t.Fatalf("index HTTP %d len=%d", rr3.Code, rr3.Body.Len())
	}
	indexHTML := rr3.Body.String()
	for _, needle := range []string{
		`apple-mobile-web-app-capable`,
		`apple-touch-icon.png`,
		`manifest.webmanifest`,
		`favicon.svg`,
		`viewport-fit=cover`,
		`dw_lang`,
		`Устройства`,
		`Потяните для обновления`,
		`Home & infrastructure`,
		`Дом и техника`,
		`owner_labels`,
		`Прочие`,
	} {
		if !strings.Contains(indexHTML, needle) {
			t.Fatalf("index.html missing %q", needle)
		}
	}

	// /manifest.webmanifest
	rrMan := httptest.NewRecorder()
	srv.ServeHTTP(rrMan, httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil))
	if rrMan.Code != http.StatusOK {
		t.Fatalf("manifest HTTP %d", rrMan.Code)
	}
	if ct := rrMan.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Fatalf("unexpected manifest Content-Type: %q", ct)
	}
	var manifest struct {
		Name            string `json:"name"`
		ShortName       string `json:"short_name"`
		StartURL        string `json:"start_url"`
		Display         string `json:"display"`
		BackgroundColor string `json:"background_color"`
		ThemeColor      string `json:"theme_color"`
		Icons           []struct {
			Src   string `json:"src"`
			Sizes string `json:"sizes"`
			Type  string `json:"type"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(rrMan.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if manifest.Display != "standalone" || manifest.ShortName != "Devices" || len(manifest.Icons) < 2 {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}

	// PNG icons: valid PNG signature + exact dimensions + opaque corner pixel
	pngChecks := []struct {
		path string
		size int
	}{
		{"/apple-touch-icon.png", 180},
		{"/icon-192.png", 192},
		{"/icon-512.png", 512},
	}
	pngSig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	for _, tc := range pngChecks {
		rrIcon := httptest.NewRecorder()
		srv.ServeHTTP(rrIcon, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rrIcon.Code != http.StatusOK {
			t.Fatalf("%s HTTP %d", tc.path, rrIcon.Code)
		}
		raw := rrIcon.Body.Bytes()
		if !bytes.HasPrefix(raw, pngSig) {
			t.Fatalf("%s missing PNG signature", tc.path)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s png.Decode: %v", tc.path, err)
		}
		b := img.Bounds()
		if b.Dx() != tc.size || b.Dy() != tc.size {
			t.Fatalf("%s want %dx%d, got %dx%d", tc.path, tc.size, tc.size, b.Dx(), b.Dy())
		}
		_, _, _, a := img.At(0, 0).RGBA()
		if a != 0xffff {
			t.Fatalf("%s corner pixel not opaque: alpha=%d", tc.path, a)
		}
	}

	// /favicon.svg
	rrSVG := httptest.NewRecorder()
	srv.ServeHTTP(rrSVG, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil))
	if rrSVG.Code != http.StatusOK || !strings.Contains(rrSVG.Body.String(), "<svg") {
		t.Fatalf("favicon.svg HTTP %d", rrSVG.Code)
	}
}

func TestStatusSorting(t *testing.T) {
	cfg := &config.Config{
		Timezone:        "America/New_York",
		PollIntervalSec: 30,
		Devices: []config.DeviceConfig{
			{ID: "never-a", Name: "Never A", MAC: "aa:00:00:00:00:01"},
			{ID: "off-old", Name: "Off Old", MAC: "aa:00:00:00:00:02"},
			{ID: "on-old", Name: "On Old", MAC: "aa:00:00:00:00:03"},
			{ID: "on-debounce", Name: "On Debounce", MAC: "aa:00:00:00:00:04"},
			{ID: "off-recent", Name: "Off Recent", MAC: "aa:00:00:00:00:05"},
			{ID: "on-new", Name: "On New", MAC: "aa:00:00:00:00:06"},
			{ID: "on-tie-1", Name: "On Tie 1", MAC: "aa:00:00:00:00:07"},
			{ID: "on-tie-2", Name: "On Tie 2", MAC: "aa:00:00:00:00:08"},
			{ID: "never-b", Name: "Never B", MAC: "aa:00:00:00:00:09"},
			{ID: "never-newer-since", Name: "Never Newer", MAC: "aa:00:00:00:00:0a"},
			{ID: "sup-off-old", Name: "Sup Off Old", MAC: "aa:00:00:00:00:0b", Supporting: true},
			{ID: "sup-on-old", Name: "Sup On Old", MAC: "aa:00:00:00:00:0c", Supporting: true},
			{ID: "sup-on-new", Name: "Sup On New", MAC: "aa:00:00:00:00:0d", Supporting: true},
			{ID: "sup-off-recent", Name: "Sup Off Recent", MAC: "aa:00:00:00:00:0e", Supporting: true},
			{ID: "sup-never", Name: "Sup Never", MAC: "aa:00:00:00:00:0f", Supporting: true},
		},
	}
	if err := cfg.ApplyDefaultsAndValidate(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Date(2027, 1, 1, 18, 0, 0, 0, time.UTC)
	if err := st.SyncConfigDevices(cfg.Devices, now); err != nil {
		t.Fatal(err)
	}

	ptr := func(t time.Time) *time.Time { return &t }
	setState := func(id string, online bool, since, lastSeen *time.Time) {
		t.Helper()
		row, err := st.GetDevice(id)
		if err != nil {
			t.Fatal(err)
		}
		row.Online = online
		row.LANOnline = online
		row.StateSince = since
		row.LastSeen = lastSeen
		row.UpdatedAt = now
		if err := st.UpdateDeviceState(*row, false, "lan"); err != nil {
			t.Fatal(err)
		}
	}

	tPoll := now
	tPrevPoll := now.Add(-30 * time.Second)
	tSinceNew := now.Add(-5 * time.Minute)
	tSinceMid := now.Add(-15 * time.Minute)
	tSinceOld := now.Add(-1 * time.Hour)
	tOffRecent := now.Add(-20 * time.Minute)
	tOffOld := now.Add(-3 * time.Hour)

	// Online devices:
	// - on-new: LastSeen=tPoll, Since=tSinceNew (newest Since -> #1)
	// - on-tie-1 & on-tie-2: LastSeen=tPoll, Since=tSinceMid (config order -> #2, #3)
	// - on-old: LastSeen=tPoll, Since=tSinceOld (#4)
	// - on-debounce: LastSeen=tPrevPoll, Since=tSinceNew (older LastSeen -> #5)
	setState("on-new", true, ptr(tSinceNew), ptr(tPoll))
	setState("on-tie-1", true, ptr(tSinceMid), ptr(tPoll))
	setState("on-tie-2", true, ptr(tSinceMid), ptr(tPoll))
	setState("on-old", true, ptr(tSinceOld), ptr(tPoll))
	setState("on-debounce", true, ptr(tSinceNew), ptr(tPrevPoll))

	// Offline devices:
	// - off-recent: LastSeen=tOffRecent (#6)
	// - off-old: LastSeen=tOffOld (#7)
	// - never-newer-since: LastSeen=nil, Since=tSinceNew (#8)
	// - never-a & never-b: LastSeen=nil, Since=tSinceOld (config order -> #9, #10)
	setState("off-recent", false, ptr(tOffRecent), ptr(tOffRecent))
	setState("off-old", false, ptr(tOffOld), ptr(tOffOld))
	setState("never-newer-since", false, ptr(tSinceNew), nil)
	setState("never-a", false, ptr(tSinceOld), nil)
	setState("never-b", false, ptr(tSinceOld), nil)

	// Supporting devices (always sorted after all primary devices, even when online!):
	setState("sup-on-new", true, ptr(tSinceNew), ptr(tPoll))
	setState("sup-on-old", true, ptr(tSinceOld), ptr(tPoll))
	setState("sup-off-recent", false, ptr(tOffRecent), ptr(tOffRecent))
	setState("sup-off-old", false, ptr(tOffOld), ptr(tOffOld))
	setState("sup-never", false, ptr(tSinceOld), nil)

	srv, err := NewServer(cfg, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.nowFn = func() time.Time { return now }

	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status HTTP %d", rr.Code)
	}
	var resp StatusResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	want := []string{
		"on-new",
		"on-tie-1",
		"on-tie-2",
		"on-old",
		"on-debounce",
		"off-recent",
		"off-old",
		"never-newer-since",
		"never-a",
		"never-b",
		"sup-on-new",
		"sup-on-old",
		"sup-off-recent",
		"sup-off-old",
		"sup-never",
	}
	if len(resp.Devices) != len(want) {
		t.Fatalf("want %d devices, got %d", len(want), len(resp.Devices))
	}
	for i, id := range want {
		if resp.Devices[i].ID != id {
			got := make([]string, len(resp.Devices))
			for j, d := range resp.Devices {
				got[j] = d.ID
			}
			t.Fatalf("unexpected order at index %d:\nwant: %v\ngot:  %v", i, want, got)
		}
		wantSup := strings.HasPrefix(id, "sup-")
		if resp.Devices[i].Supporting != wantSup {
			t.Fatalf("device %q: want supporting=%v, got %v", id, wantSup, resp.Devices[i].Supporting)
		}
	}
}
