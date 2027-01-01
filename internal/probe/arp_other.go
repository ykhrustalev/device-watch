//go:build !linux

package probe

import (
	"context"
	"fmt"
)

type ARPResult struct {
	ByMAC map[string]string
	ByIP  map[string]string
}

type ARPProber struct {
	IfaceName string
}

func (p *ARPProber) KernelARPCache() map[string]string {
	return map[string]string{}
}

func (p *ARPProber) Probe(ctx context.Context, targetIPs []string, sweep bool) (*ARPResult, error) {
	return nil, fmt.Errorf("AF_PACKET ARP probing is only supported on Linux")
}
