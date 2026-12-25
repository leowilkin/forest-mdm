package app

import (
	"net"
	"testing"
)

func TestPublicIP(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34":       true,
		"2606:4700::1111":     true,
		"127.0.0.1":           false,
		"10.0.0.1":            false,
		"100.64.0.1":          false,
		"192.0.0.8":           false,
		"198.18.0.1":          false,
		"169.254.169.254":     false,
		"::ffff:10.0.0.1":     false,
		"::1":                 false,
		"fd00::1":             false,
		"64:ff9b::a00:1":      false, // NAT64 of 10.0.0.1
		"2002:a00:1::1":       false, // 6to4 of 10.0.0.1
		"2001:0:4136:e378::1": false, // Teredo
		"2001:db8::1":         false,
	} {
		if got := publicIP(net.ParseIP(addr)); got != want {
			t.Errorf("publicIP(%s) = %v, want %v", addr, got, want)
		}
	}
}
