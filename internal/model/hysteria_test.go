package model

import (
	"strings"
	"testing"
)

func TestHysteria2NormalizationPreservesTLSAndPortHopping(t *testing.T) {
	n := Node{
		Protocol:  "hysteria2",
		Server:    "example.com",
		Port:      443,
		Auth:      "test-auth",
		CertPin:   strings.Repeat("A", 64) + "," + strings.Repeat("b", 64),
		PortRange: "20000 - 20100, 21000-21100",
	}
	if err := n.Normalize(); err != nil {
		t.Fatal("valid Hysteria2 node rejected")
	}
	if n.Network != "hysteria" || n.Security != "tls" {
		t.Fatalf("unexpected transport defaults: network=%q security=%q", n.Network, n.Security)
	}
	if n.CertPin != strings.Repeat("a", 64)+","+strings.Repeat("b", 64) {
		t.Fatal("certificate pins were not normalized")
	}
	if n.PortRange != "20000-20100,21000-21100" {
		t.Fatal("port hopping ranges were not normalized")
	}
}

func TestHysteria2RejectsInvalidAuthenticationPinAndPortRange(t *testing.T) {
	base := Node{Protocol: "hysteria2", Server: "example.com", Port: 443, Auth: "test-auth"}
	for name, mutate := range map[string]func(*Node){
		"missing auth": func(n *Node) { n.Auth = "" },
		"invalid pin":  func(n *Node) { n.CertPin = "bad-pin" },
		"bad port":     func(n *Node) { n.PortRange = "65535-65536" },
		"descending":   func(n *Node) { n.PortRange = "200-100" },
		"empty range":  func(n *Node) { n.PortRange = "200-300," },
		"wrong network": func(n *Node) {
			n.Network = "ws"
		},
		"wrong security": func(n *Node) {
			n.Security = "reality"
		},
	} {
		t.Run(name, func(t *testing.T) {
			n := base
			mutate(&n)
			if err := n.Normalize(); err == nil {
				t.Fatal("invalid Hysteria2 node accepted")
			}
		})
	}
}

func TestNonHysteriaNodeCannotSilentlyCarryHysteriaFields(t *testing.T) {
	n := Node{Protocol: "socks", Server: "example.com", Port: 1080, Auth: "test-auth"}
	if err := n.Normalize(); err == nil {
		t.Fatal("Hysteria2-only field was silently ignored")
	}
}
