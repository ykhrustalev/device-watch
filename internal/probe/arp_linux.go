//go:build linux

package probe

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

type ARPResult struct {
	ByMAC map[string]string // lowercase mac -> ipv4
	ByIP  map[string]string // ipv4 -> lowercase mac
}

type ARPProber struct {
	IfaceName string
}

func htons(v uint16) uint16 {
	return (v << 8) | (v >> 8)
}

func (p *ARPProber) interfaceInfo() (*net.Interface, net.IP, *net.IPNet, error) {
	iface, err := net.InterfaceByName(p.IfaceName)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("interface %q: %w", p.IfaceName, err)
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("interface %q addrs: %w", p.IfaceName, err)
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if ip4 := ipNet.IP.To4(); ip4 != nil {
			masked := &net.IPNet{
				IP:   ip4.Mask(ipNet.Mask),
				Mask: ipNet.Mask,
			}
			return iface, ip4, masked, nil
		}
	}
	return nil, nil, nil, fmt.Errorf("interface %q has no IPv4 address", p.IfaceName)
}

// KernelARPCache reads /proc/net/arp for entries on this interface (mac -> ip).
func (p *ARPProber) KernelARPCache() map[string]string {
	out := make(map[string]string)
	f, err := os.Open("/proc/net/arp")
	if err != nil {
		return out
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	first := true
	for sc.Scan() {
		if first {
			first = false
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 6 {
			continue
		}
		ipStr, flags, macStr, dev := fields[0], fields[2], strings.ToLower(fields[3]), fields[5]
		if dev != p.IfaceName || flags == "0x0" || macStr == "00:00:00:00:00:00" {
			continue
		}
		if ip := net.ParseIP(ipStr).To4(); ip != nil {
			out[macStr] = ip.String()
		}
	}
	return out
}

// Probe sends ARP requests to targetIPs (and optionally sweeps the local /24
// if sweep is true) and collects live ARP replies.
func (p *ARPProber) Probe(ctx context.Context, targetIPs []string, sweep bool) (*ARPResult, error) {
	iface, srcIP, subnet, err := p.interfaceInfo()
	if err != nil {
		return nil, err
	}

	proto := htons(unix.ETH_P_ARP)
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW, int(proto))
	if err != nil {
		return nil, fmt.Errorf("open AF_PACKET socket (needs CAP_NET_RAW): %w", err)
	}
	defer unix.Close(fd)

	bindAddr := &unix.SockaddrLinklayer{
		Protocol: proto,
		Ifindex:  iface.Index,
	}
	if err := unix.Bind(fd, bindAddr); err != nil {
		return nil, fmt.Errorf("bind AF_PACKET on %s: %w", p.IfaceName, err)
	}

	// Short read timeout so we can check deadline & context cleanly.
	tv := unix.Timeval{Usec: 150000}
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
		return nil, fmt.Errorf("set SO_RCVTIMEO: %w", err)
	}

	sendAddr := &unix.SockaddrLinklayer{
		Protocol: proto,
		Ifindex:  iface.Index,
		Halen:    6,
		Addr:     [8]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0, 0},
	}

	seenTargets := make(map[string]bool)
	var sendList []net.IP
	for _, s := range targetIPs {
		ip := net.ParseIP(s).To4()
		if ip == nil || ip.Equal(srcIP) || seenTargets[ip.String()] {
			continue
		}
		seenTargets[ip.String()] = true
		sendList = append(sendList, ip)
	}
	if sweep {
		for _, ip := range EnumerateSubnetIPs(subnet, srcIP) {
			if !seenTargets[ip.String()] {
				seenTargets[ip.String()] = true
				sendList = append(sendList, ip)
			}
		}
	}

	res := &ARPResult{
		ByMAC: make(map[string]string),
		ByIP:  make(map[string]string),
	}
	selfMAC := NormalizeMAC(iface.HardwareAddr)
	// Seed the local host itself when the interface is up (a host cannot ARP itself).
	if iface.Flags&net.FlagUp != 0 && selfMAC != "" && srcIP != nil {
		res.ByMAC[selfMAC] = srcIP.String()
		res.ByIP[srcIP.String()] = selfMAC
	}
	if len(sendList) == 0 {
		return res, nil
	}

	recvDone := make(chan struct{})

	listenDur := 1500 * time.Millisecond
	if sweep {
		// 2 paced rounds (~650ms) + ~2s receive tail for Wi-Fi power-save replies.
		listenDur = 2700 * time.Millisecond
	}
	deadline := time.Now().Add(listenDur)

	go func() {
		defer close(recvDone)
		buf := make([]byte, 1500)
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return
			}
			n, _, err := unix.Recvfrom(fd, buf, 0)
			if err != nil {
				continue
			}
			pkt, ok := ParseARPFrame(buf[:n])
			if !ok {
				continue
			}
			mac := NormalizeMAC(pkt.SenderMAC)
			ip := pkt.SenderIP.To4()
			if mac == selfMAC || ip == nil || ip.IsUnspecified() {
				continue
			}
			// Accept ARP replies and gratuitous ARP requests from peers.
			res.ByMAC[mac] = ip.String()
			res.ByIP[ip.String()] = mac
		}
	}()

	// Send two rounds (150ms apart) so Wi-Fi devices in power-save catch at least one.
	const rounds = 2
	for r := 0; r < rounds; r++ {
		if r > 0 {
			select {
			case <-ctx.Done():
				<-recvDone
				return res, ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		for _, ip := range sendList {
			if ctx.Err() != nil {
				<-recvDone
				return res, ctx.Err()
			}
			frame, err := BuildARPRequestFrame(iface.HardwareAddr, srcIP, ip)
			if err != nil {
				continue
			}
			_ = unix.Sendto(fd, frame, 0, sendAddr)
			if sweep {
				time.Sleep(1 * time.Millisecond)
			}
		}
	}

	<-recvDone
	return res, nil
}
