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

type tsNodeJSON struct {
	TailscaleIPs []string `json:"TailscaleIPs"`
	Online       bool     `json:"Online"`
}

type tsStatusJSON struct {
	Self *tsNodeJSON           `json:"Self"`
	Peer map[string]tsNodeJSON `json:"Peer"`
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
	return parseTailscaleStatus(out)
}

func parseTailscaleStatus(raw []byte) (map[string]bool, error) {
	var parsed tsStatusJSON
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	res := make(map[string]bool, len(parsed.Peer)+1)
	if parsed.Self != nil {
		for _, ip := range parsed.Self.TailscaleIPs {
			res[ip] = parsed.Self.Online
		}
	}
	for _, p := range parsed.Peer {
		for _, ip := range p.TailscaleIPs {
			res[ip] = p.Online
		}
	}
	return res, nil
}
