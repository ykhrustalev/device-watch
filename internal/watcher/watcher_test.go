package watcher

import (
	"context"
	"testing"
	"time"

	"github.com/ykhrustalev/device-watch/internal/config"
	"github.com/ykhrustalev/device-watch/internal/probe"
	"github.com/ykhrustalev/device-watch/internal/store"
)

type fakeLAN struct {
	res         *probe.ARPResult
	sweepRes    *probe.ARPResult
	sweeps      int
	targeted    int
	lastTargets []string
}

func (f *fakeLAN) KernelARPCache() map[string]string { return map[string]string{} }
func (f *fakeLAN) Probe(_ context.Context, targets []string, sweep bool) (*probe.ARPResult, error) {
	f.lastTargets = append([]string(nil), targets...)
	if sweep {
		f.sweeps++
		if f.sweepRes != nil {
			return f.sweepRes, nil
		}
	} else {
		f.targeted++
	}
	if f.res == nil {
		return &probe.ARPResult{ByMAC: map[string]string{}, ByIP: map[string]string{}}, nil
	}
	// Return fresh copies so watcher mutations don't alias.
	out := &probe.ARPResult{ByMAC: map[string]string{}, ByIP: map[string]string{}}
	for k, v := range f.res.ByMAC {
		out.ByMAC[k] = v
	}
	for k, v := range f.res.ByIP {
		out.ByIP[k] = v
	}
	return out, nil
}

type fakeTS struct {
	online map[string]bool
	calls  int
}

func (f *fakeTS) OnlineByIP(_ context.Context) (map[string]bool, error) {
	f.calls++
	return f.online, nil
}

func TestWatcherDebounceAndDHCPDiscovery(t *testing.T) {
	cfg := &config.Config{
		Interface:        "enp2s0",
		PollIntervalSec:  30,
		SweepIntervalSec: 120,
		OfflineThreshold: 2,
		Timezone:         "America/New_York",
		Devices: []config.DeviceConfig{{
			ID:          "oleg",
			Name:        "Oleg",
			MAC:         "58:cd:c9:7f:56:c5",
			IP:          "10.129.64.11",
			TailscaleIP: "100.64.0.5",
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

	now := time.Date(2027, 1, 1, 15, 0, 0, 0, time.UTC)
	if err := st.SyncConfigDevices(cfg.Devices, now); err != nil {
		t.Fatal(err)
	}

	lan := &fakeLAN{
		res: &probe.ARPResult{
			ByMAC: map[string]string{"58:cd:c9:7f:56:c5": "10.129.64.11"},
			ByIP:  map[string]string{"10.129.64.11": "58:cd:c9:7f:56:c5"},
		},
	}
	ts := &fakeTS{online: map[string]bool{"100.64.0.5": false}}
	w := New(cfg, st, lan, ts)
	w.nowFn = func() time.Time { return now }

	// Poll 1: LAN hit even with Tailscale off -> online!
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	d, _ := st.GetDevice("oleg")
	if !d.Online || !d.LANOnline || d.TailscaleOnline {
		t.Fatalf("expected online via LAN only, got %+v", d)
	}

	// Poll 2: 1 miss -> stays online due to OfflineThreshold=2
	now = now.Add(30 * time.Second)
	lan.res = nil
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	d, _ = st.GetDevice("oleg")
	if !d.Online || d.MissCount != 1 {
		t.Fatalf("expected still online after 1 miss, got %+v", d)
	}

	// Poll 3: 2nd miss -> transitions offline
	now = now.Add(30 * time.Second)
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	d, _ = st.GetDevice("oleg")
	if d.Online {
		t.Fatalf("expected offline after 2 misses, got %+v", d)
	}

	// Poll 4: 3 minutes later, DHCP moved laptop to .42 -> sweep catches it!
	now = now.Add(3 * time.Minute)
	lan.sweepRes = &probe.ARPResult{
		ByMAC: map[string]string{"58:cd:c9:7f:56:c5": "10.129.64.42"},
		ByIP:  map[string]string{"10.129.64.42": "58:cd:c9:7f:56:c5"},
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	d, _ = st.GetDevice("oleg")
	if !d.Online || d.LastIP != "10.129.64.42" {
		t.Fatalf("expected online at new DHCP IP 10.129.64.42, got %+v", d)
	}
}

func TestWatcherMACOnlyDeviceDiscovery(t *testing.T) {
	cfg := &config.Config{
		Interface:        "enp2s0",
		PollIntervalSec:  30,
		SweepIntervalSec: 120,
		OfflineThreshold: 2,
		Timezone:         "America/New_York",
		Devices: []config.DeviceConfig{{
			ID:     "chromebook",
			Name:   "Chromebook",
			Device: "Chromebook",
			MAC:    "AA:BB:CC:DD:EE:01",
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

	now := time.Date(2027, 1, 1, 15, 0, 0, 0, time.UTC)
	if err := st.SyncConfigDevices(cfg.Devices, now); err != nil {
		t.Fatal(err)
	}

	lan := &fakeLAN{
		sweepRes: &probe.ARPResult{
			ByMAC: map[string]string{"aa:bb:cc:dd:ee:01": "10.129.64.77"},
			ByIP:  map[string]string{"10.129.64.77": "aa:bb:cc:dd:ee:01"},
		},
	}
	ts := &fakeTS{online: map[string]bool{}}
	w := New(cfg, st, lan, ts)
	w.nowFn = func() time.Time { return now }

	// Poll 1: No known IP yet -> skips empty targeted probe, runs sweep, discovers .77.
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lan.targeted != 0 || lan.sweeps != 1 {
		t.Fatalf("expected 0 targeted and 1 sweep on initial MAC-only poll, got targeted=%d sweeps=%d", lan.targeted, lan.sweeps)
	}
	if ts.calls != 0 {
		t.Fatalf("expected 0 tailscale calls when no device has tailscale_ip, got %d", ts.calls)
	}
	d, _ := st.GetDevice("chromebook")
	if !d.Online || !d.LANOnline || d.TailscaleOnline || d.LastIP != "10.129.64.77" {
		t.Fatalf("expected online via LAN at 10.129.64.77, got %+v", d)
	}

	// Poll 2: Uses discovered LastIP for fast targeted probe without sweeping.
	now = now.Add(30 * time.Second)
	lan.res = &probe.ARPResult{
		ByMAC: map[string]string{"aa:bb:cc:dd:ee:01": "10.129.64.77"},
		ByIP:  map[string]string{"10.129.64.77": "aa:bb:cc:dd:ee:01"},
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lan.targeted != 1 || lan.sweeps != 1 {
		t.Fatalf("expected targeted probe without extra sweep, got targeted=%d sweeps=%d", lan.targeted, lan.sweeps)
	}
	if len(lan.lastTargets) != 1 || lan.lastTargets[0] != "10.129.64.77" {
		t.Fatalf("expected targeted IP 10.129.64.77, got %v", lan.lastTargets)
	}
}
