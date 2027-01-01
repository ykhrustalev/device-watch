package probe

import (
	"net"
	"testing"
)

func TestBuildAndParseARPRequestFrame(t *testing.T) {
	srcMAC, _ := net.ParseMAC("aa:bb:cc:dd:ee:ff")
	srcIP := net.ParseIP("10.129.64.23")
	dstIP := net.ParseIP("10.129.64.10")

	frame, err := BuildARPRequestFrame(srcMAC, srcIP, dstIP)
	if err != nil {
		t.Fatalf("BuildARPRequestFrame: %v", err)
	}
	pkt, ok := ParseARPFrame(frame)
	if !ok {
		t.Fatalf("ParseARPFrame returned false")
	}
	if pkt.Op != arpOpRequest {
		t.Fatalf("want op=%d, got %d", arpOpRequest, pkt.Op)
	}
	if NormalizeMAC(pkt.SenderMAC) != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("unexpected sender mac: %s", pkt.SenderMAC)
	}
	if !pkt.SenderIP.Equal(srcIP.To4()) {
		t.Fatalf("unexpected sender ip: %s", pkt.SenderIP)
	}
	if !pkt.TargetIP.Equal(dstIP.To4()) {
		t.Fatalf("unexpected target ip: %s", pkt.TargetIP)
	}
}

func TestEnumerateSubnetIPs(t *testing.T) {
	_, ipNet, _ := net.ParseCIDR("10.129.64.0/24")
	self := net.ParseIP("10.129.64.23")
	ips := EnumerateSubnetIPs(ipNet, self)
	if len(ips) != 253 {
		t.Fatalf("want 253 hosts (254 minus self), got %d", len(ips))
	}
	for _, ip := range ips {
		if ip.Equal(self) {
			t.Fatalf("self IP should be excluded")
		}
	}
}
