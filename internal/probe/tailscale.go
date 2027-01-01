package probe

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"
)

type TailscaleProber struct {
	Bin string
}

type tsStatusJSON struct {
	Peer map[string]struct {
		TailscaleIPs []string `json:"TailscaleIPs"`
		Online       bool     `json:"Online"`
	} `json:"Peer"`
}

// OnlineByIP runs `tailscale status --json` and returns a map of Tailscale IP -> online.
func (t *TailscaleProber) OnlineByIP(ctx context.Context) (map[string]bool, error) {
	if t == nil || t.Bin == "" {
		return nil, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(cctx, t.Bin, "status", "--json").Output()
	if err != nil {
		return nil, err
	}
	var parsed tsStatusJSON
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, err
	}
	res := make(map[string]bool, len(parsed.Peer))
	for _, p := range parsed.Peer {
		for _, ip := range p.TailscaleIPs {
			res[ip] = p.Online
		}
	}
	return res, nil
}
