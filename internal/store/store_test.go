package store

import (
	"testing"
	"time"

	"github.com/ykhrustalev/device-watch/internal/config"
)

func TestStoreLifecycleAndDailyTotals(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	loc, _ := time.LoadLocation("America/New_York")
	base := time.Date(2027, 1, 1, 9, 0, 0, 0, loc).UTC()

	err = st.SyncConfigDevices([]config.DeviceConfig{{
		ID:          "aleksandr",
		Name:        "Aleksandr",
		Device:      "DESKTOP-G2P96FO",
		MAC:         "d8:b3:2f:71:37:c5",
		IP:          "10.129.64.10",
		TailscaleIP: "100.64.0.13",
	}}, base)
	if err != nil {
		t.Fatalf("SyncConfigDevices: %v", err)
	}

	// Online 09:00 -> 10:30 (90m = 5400s), offline 10:30 -> 11:00, online 11:00 -> 11:30 (30m = 1800s)
	d, err := st.GetDevice("aleksandr")
	if err != nil {
		t.Fatalf("GetDevice: %v", err)
	}

	t1 := base
	d.Online, d.LANOnline, d.StateSince, d.LastSeen, d.UpdatedAt = true, true, &t1, &t1, t1
	if err := st.UpdateDeviceState(*d, true, "lan"); err != nil {
		t.Fatalf("update 1: %v", err)
	}

	t2 := base.Add(90 * time.Minute)
	d.Online, d.LANOnline, d.StateSince, d.UpdatedAt = false, false, &t2, t2
	if err := st.UpdateDeviceState(*d, true, "none"); err != nil {
		t.Fatalf("update 2: %v", err)
	}

	t3 := base.Add(120 * time.Minute)
	d.Online, d.LANOnline, d.StateSince, d.LastSeen, d.UpdatedAt = true, true, &t3, &t3, t3
	if err := st.UpdateDeviceState(*d, true, "lan+tailscale"); err != nil {
		t.Fatalf("update 3: %v", err)
	}

	now := base.Add(150 * time.Minute)
	events, err := st.EventsSince("aleksandr", base.Add(-48*time.Hour))
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("want 3 events, got %d", len(events))
	}

	daily := ComputeDailyTotals(events, true, now, loc, 2)
	if len(daily) != 2 {
		t.Fatalf("want 2 days, got %d", len(daily))
	}
	if daily[1].Date != "2027-01-01" || daily[1].OnlineSec != 7200 {
		t.Fatalf("want today 2027-01-01 online_sec=7200, got %+v", daily[1])
	}

	todayStart := time.Date(2027, 1, 1, 0, 0, 0, 0, loc).UTC()
	firstOn := FirstOnlineSince(events, true, todayStart, now)
	if firstOn == nil || !firstOn.Equal(t1) {
		t.Fatalf("want FirstOnlineSince=%v, got %v", t1, firstOn)
	}

	// Never online during a prior day window
	prevDayStart := todayStart.AddDate(0, 0, -1)
	if got := FirstOnlineSince(events, false, prevDayStart, todayStart); got != nil {
		t.Fatalf("expected nil FirstOnlineSince on prior day, got %v", got)
	}
}
