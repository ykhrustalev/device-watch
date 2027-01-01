package watcher

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/ykhrustalev/device-watch/internal/config"
	"github.com/ykhrustalev/device-watch/internal/probe"
	"github.com/ykhrustalev/device-watch/internal/store"
)

type LANProber interface {
	KernelARPCache() map[string]string
	Probe(ctx context.Context, targetIPs []string, sweep bool) (*probe.ARPResult, error)
}

type TSProber interface {
	OnlineByIP(ctx context.Context) (map[string]bool, error)
}

type Watcher struct {
	cfg   *config.Config
	store *store.Store
	lan   LANProber
	ts    TSProber
	nowFn func() time.Time

	mu           sync.Mutex
	lastSweep    time.Time
	lastPollAt   time.Time
	lastPollErr  string
	deviceOrder  []string
}

func New(cfg *config.Config, st *store.Store, lan LANProber, ts TSProber) *Watcher {
	order := make([]string, len(cfg.Devices))
	for i, d := range cfg.Devices {
		order[i] = d.ID
	}
	return &Watcher{
		cfg:         cfg,
		store:       st,
		lan:         lan,
		ts:          ts,
		nowFn:       func() time.Time { return time.Now().UTC() },
		deviceOrder: order,
	}
}

func (w *Watcher) LastPollInfo() (time.Time, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastPollAt, w.lastPollErr
}

func (w *Watcher) Run(ctx context.Context) {
	// Poll immediately on startup.
	if err := w.PollOnce(ctx); err != nil {
		log.Printf("poll error: %v", err)
	}

	ticker := time.NewTicker(time.Duration(w.cfg.PollIntervalSec) * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.PollOnce(ctx); err != nil && ctx.Err() == nil {
				log.Printf("poll error: %v", err)
			}
		}
	}
}

func (w *Watcher) PollOnce(ctx context.Context) error {
	now := w.nowFn()
	rows, err := w.store.ListDevices(w.deviceOrder)
	if err != nil {
		w.recordPollStatus(now, err)
		return err
	}

	var arpRes *probe.ARPResult
	var lanErr error

	if w.lan != nil && w.cfg.Interface != "" {
		cache := w.lan.KernelARPCache()
		var targets []string
		hasMACWithoutIP := false
		for _, r := range rows {
			foundTarget := false
			if r.MAC != "" {
				if cachedIP, ok := cache[r.MAC]; ok && cachedIP != "" {
					targets = append(targets, cachedIP)
					foundTarget = true
				}
			}
			if r.LastIP != "" {
				targets = append(targets, r.LastIP)
				foundTarget = true
			}
			if r.ConfiguredIP != "" && r.ConfiguredIP != r.LastIP {
				targets = append(targets, r.ConfiguredIP)
				foundTarget = true
			}
			if r.MAC != "" && !foundTarget {
				hasMACWithoutIP = true
			}
		}

		// Targeted ARP pass first (fast, ~4 packets) when we have candidate IPs.
		arpRes = &probe.ARPResult{
			ByMAC: make(map[string]string),
			ByIP:  make(map[string]string),
		}
		if len(targets) > 0 {
			arpRes, lanErr = w.lan.Probe(ctx, targets, false)
		}
		if lanErr == nil {
			// Check if any MAC-tracked device missed the targeted pass.
			missingMAC := hasMACWithoutIP
			if !missingMAC {
				for _, r := range rows {
					if r.MAC != "" {
						if _, ok := arpRes.ByMAC[r.MAC]; !ok {
							missingMAC = true
							break
						}
					}
				}
			}
			// Sweep subnet periodically when a MAC device didn't answer at its
			// last-known IP (catches initial discovery and DHCP lease changes).
			sweepInterval := time.Duration(w.cfg.SweepIntervalSec) * time.Second
			w.mu.Lock()
			dueForSweep := w.lastSweep.IsZero() || now.Sub(w.lastSweep) >= sweepInterval
			w.mu.Unlock()

			if missingMAC && dueForSweep {
				sweepRes, sErr := w.lan.Probe(ctx, targets, true)
				if sErr != nil {
					lanErr = sErr
				} else if sweepRes != nil {
					for m, ip := range sweepRes.ByMAC {
						arpRes.ByMAC[m] = ip
					}
					for ip, m := range sweepRes.ByIP {
						arpRes.ByIP[ip] = m
					}
					w.mu.Lock()
					w.lastSweep = now
					w.mu.Unlock()
				}
			}
		}
	}

	hasTailscale := false
	for _, r := range rows {
		if r.TailscaleIP != "" {
			hasTailscale = true
			break
		}
	}

	var tsOnline map[string]bool
	if w.ts != nil && hasTailscale {
		if m, err := w.ts.OnlineByIP(ctx); err == nil {
			tsOnline = m
		} else {
			log.Printf("warn: tailscale probe failed: %v", err)
		}
	}

	for _, r := range rows {
		lanHit := false
		detectedIP := r.LastIP

		if arpRes != nil {
			if r.MAC != "" {
				if ip, ok := arpRes.ByMAC[r.MAC]; ok {
					lanHit = true
					detectedIP = ip
				}
			}
			if !lanHit && r.MAC == "" {
				// IP-only watch
				if r.LastIP != "" {
					if _, ok := arpRes.ByIP[r.LastIP]; ok {
						lanHit = true
					}
				} else if r.ConfiguredIP != "" {
					if _, ok := arpRes.ByIP[r.ConfiguredIP]; ok {
						lanHit = true
						detectedIP = r.ConfiguredIP
					}
				}
			}
		}

		tsHit := false
		if r.TailscaleIP != "" && tsOnline != nil {
			tsHit = tsOnline[r.TailscaleIP]
		}

		anyHit := lanHit || tsHit
		source := sourceName(lanHit, tsHit)

		next := r
		next.LastIP = detectedIP
		next.LANOnline = lanHit
		next.TailscaleOnline = tsHit
		next.UpdatedAt = now

		recordEvent := false
		isFirstObservation := r.StateSince == nil

		if anyHit {
			next.MissCount = 0
			ts := now
			next.LastSeen = &ts
			if isFirstObservation || !r.Online {
				next.Online = true
				next.StateSince = &ts
				recordEvent = true
			}
		} else {
			if isFirstObservation {
				ts := now
				next.Online = false
				next.StateSince = &ts
				next.MissCount = w.cfg.OfflineThreshold
				recordEvent = true
			} else if r.Online {
				next.MissCount = r.MissCount + 1
				if next.MissCount >= w.cfg.OfflineThreshold {
					ts := now
					next.Online = false
					next.StateSince = &ts
					recordEvent = true
				}
			}
		}

		if err := w.store.UpdateDeviceState(next, recordEvent, source); err != nil {
			log.Printf("update device %q failed: %v", r.ID, err)
		} else if recordEvent {
			state := "offline"
			if next.Online {
				state = "online"
			}
			log.Printf("device=%s state=%s source=%s ip=%s", next.ID, state, source, next.LastIP)
		}
	}

	w.recordPollStatus(now, lanErr)
	return lanErr
}

func (w *Watcher) recordPollStatus(now time.Time, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastPollAt = now
	if err != nil {
		w.lastPollErr = err.Error()
	} else {
		w.lastPollErr = ""
	}
}

func sourceName(lan, ts bool) string {
	switch {
	case lan && ts:
		return "lan+tailscale"
	case lan:
		return "lan"
	case ts:
		return "tailscale"
	default:
		return "none"
	}
}
