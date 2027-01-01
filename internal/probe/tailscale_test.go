package probe

import "testing"

func TestParseTailscaleStatusIncludesSelfAndPeers(t *testing.T) {
	const sample = `{
		"Self": {
			"TailscaleIPs": ["100.64.0.8", "fd7a:115c:a1e0::8"],
			"Online": true
		},
		"Peer": {
			"node-a": {
				"TailscaleIPs": ["100.64.0.13"],
				"Online": true
			},
			"node-b": {
				"TailscaleIPs": ["100.64.0.5"],
				"Online": false
			}
		}
	}`

	got, err := parseTailscaleStatus([]byte(sample))
	if err != nil {
		t.Fatalf("parseTailscaleStatus: %v", err)
	}
	if !got["100.64.0.8"] || !got["fd7a:115c:a1e0::8"] {
		t.Fatalf("expected Self IPs to be online, got %+v", got)
	}
	if !got["100.64.0.13"] {
		t.Fatalf("expected online peer 100.64.0.13, got %+v", got)
	}
	if v, ok := got["100.64.0.5"]; !ok || v {
		t.Fatalf("expected offline peer 100.64.0.5=false, got ok=%v v=%v", ok, v)
	}
}
