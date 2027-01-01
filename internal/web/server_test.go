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
			Name:        "Aleksandr",
			Labels:      map[string]string{"RU": "Александр"},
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
	if resp.Devices[0].Labels["ru"] != "Александр" {
		t.Fatalf("want aleksandr labels.ru=Александр, got %+v", resp.Devices[0].Labels)
	}
	if len(resp.Devices[1].Labels) != 0 {
		t.Fatalf("expected empty labels for chromebook, got %+v", resp.Devices[1].Labels)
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
