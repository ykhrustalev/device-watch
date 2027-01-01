package probe

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
)

const (
	ethHeaderLen = 14
	arpPacketLen = 28
	ethTypeARP   = 0x0806
	arpOpRequest = 1
	arpOpReply   = 2
)

type ARPPacket struct {
	Op        uint16
	SenderMAC net.HardwareAddr
	SenderIP  net.IP
	TargetMAC net.HardwareAddr
	TargetIP  net.IP
}

func BuildARPRequestFrame(srcMAC net.HardwareAddr, srcIP, dstIP net.IP) ([]byte, error) {
	if len(srcMAC) != 6 {
		return nil, fmt.Errorf("invalid src MAC length: %d", len(srcMAC))
	}
	sIP := srcIP.To4()
	dIP := dstIP.To4()
	if sIP == nil || dIP == nil {
		return nil, fmt.Errorf("src and dst must be IPv4")
	}

	frame := make([]byte, ethHeaderLen+arpPacketLen)
	// Broadcast Ethernet destination
	for i := 0; i < 6; i++ {
		frame[i] = 0xff
	}
	copy(frame[6:12], srcMAC)
	binary.BigEndian.PutUint16(frame[12:14], ethTypeARP)

	arp := frame[ethHeaderLen:]
	binary.BigEndian.PutUint16(arp[0:2], 1)            // Ethernet
	binary.BigEndian.PutUint16(arp[2:4], 0x0800)       // IPv4
	arp[4] = 6                                         // HLEN
	arp[5] = 4                                         // PLEN
	binary.BigEndian.PutUint16(arp[6:8], arpOpRequest) // Request
	copy(arp[8:14], srcMAC)
	copy(arp[14:18], sIP)
	// Target MAC is 00:00:00:00:00:00
	copy(arp[24:28], dIP)
	return frame, nil
}

func ParseARPFrame(frame []byte) (*ARPPacket, bool) {
	if len(frame) < ethHeaderLen+arpPacketLen {
		return nil, false
	}
	if binary.BigEndian.Uint16(frame[12:14]) != ethTypeARP {
		return nil, false
	}
	arp := frame[ethHeaderLen:]
	hwType := binary.BigEndian.Uint16(arp[0:2])
	protoType := binary.BigEndian.Uint16(arp[2:4])
	if hwType != 1 || protoType != 0x0800 || arp[4] != 6 || arp[5] != 4 {
		return nil, false
	}
	op := binary.BigEndian.Uint16(arp[6:8])
	if op != arpOpRequest && op != arpOpReply {
		return nil, false
	}
	senderMAC := make(net.HardwareAddr, 6)
	copy(senderMAC, arp[8:14])
	senderIP := make(net.IP, 4)
	copy(senderIP, arp[14:18])
	targetMAC := make(net.HardwareAddr, 6)
	copy(targetMAC, arp[18:24])
	targetIP := make(net.IP, 4)
	copy(targetIP, arp[24:28])

	return &ARPPacket{
		Op:        op,
		SenderMAC: senderMAC,
		SenderIP:  senderIP,
		TargetMAC: targetMAC,
		TargetIP:  targetIP,
	}, true
}

func NormalizeMAC(mac net.HardwareAddr) string {
	return strings.ToLower(mac.String())
}

// EnumerateSubnetIPs returns usable host IPv4s in ipNet (capped at /24 = 254 hosts),
// excluding selfIP.
func EnumerateSubnetIPs(ipNet *net.IPNet, selfIP net.IP) []net.IP {
	if ipNet == nil {
		return nil
	}
	base := ipNet.IP.To4()
	if base == nil {
		return nil
	}
	ones, bits := ipNet.Mask.Size()
	if bits != 32 || ones < 24 || ones >= 31 {
		// Fall back to /24 around selfIP if mask is wider than /24
		if ones < 24 && selfIP.To4() != nil {
			s := selfIP.To4()
			base = net.IPv4(s[0], s[1], s[2], 0).To4()
			ones = 24
		} else {
			return nil
		}
	}
	hostCount := 1 << (32 - ones)
	start := binary.BigEndian.Uint32(base)
	self4 := selfIP.To4()
	var ips []net.IP
	for i := 1; i < hostCount-1; i++ {
		v := start + uint32(i)
		ip := make(net.IP, 4)
		binary.BigEndian.PutUint32(ip, v)
		if self4 != nil && ip.Equal(self4) {
			continue
		}
		ips = append(ips, ip)
	}
	return ips
}
