package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	if resp.Devices[1].TailscaleIP != "" || resp.Devices[1].LANIP != "" || resp.Devices[1].MAC != "aa:bb:cc:dd:ee:01" {
		t.Fatalf("unexpected MAC-only device DTO: %+v", resp.Devices[1])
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
}
