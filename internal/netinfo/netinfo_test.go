package netinfo

import (
	"net/netip"
	"testing"
)

func TestScorePrefersRealHomeLAN(t *testing.T) {
	ip := netip.MustParseAddr
	pref := ip("10.0.0.5")
	cases := []struct {
		name  string
		addr  netip.Addr
		iface string
	}{
		{"default route", ip("10.0.0.5"), "Ethernet"},
		{"home wifi", ip("192.168.1.20"), "Wi-Fi"},
		{"corp", ip("10.1.2.3"), "eth1"},
		{"docker", ip("172.17.0.1"), "docker0"},
	}
	for i := 1; i < len(cases); i++ {
		prev, cur := cases[i-1], cases[i]
		if Score(prev.addr, prev.iface, pref) <= Score(cur.addr, cur.iface, pref) {
			t.Errorf("%s should outrank %s", prev.name, cur.name)
		}
	}
}

func TestVirtualAdaptersLose(t *testing.T) {
	ip := netip.MustParseAddr
	wsl := Score(ip("172.20.1.1"), "vEthernet (WSL)", netip.Addr{})
	lan := Score(ip("172.20.1.2"), "Ethernet 2", netip.Addr{})
	if wsl >= lan {
		t.Fatalf("virtual adapter scored %d, physical %d", wsl, lan)
	}
}

func TestVPNDefaultRouteLosesToLAN(t *testing.T) {
	ip := netip.MustParseAddr
	vpn := ip("10.157.122.13")
	if Score(vpn, "Mullvad", vpn) >= Score(ip("192.168.1.130"), "Ethernet", vpn) {
		t.Fatal("a VPN tunnel holding the default route must not beat the real LAN")
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1":          true,
		"127.0.0.1:7777":     true,
		"127.4.5.6":          true,
		"localhost:7777":     true,
		"LOCALHOST":          true,
		"[::1]:7777":         true,
		"::1":                true,
		"192.168.1.10:7777":  false,
		"evil.example":       false,
		"localhost.evil.com": false,
		"":                   false,
	} {
		if got := IsLoopbackHost(host); got != want {
			t.Errorf("IsLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestLANAddrsArePrivateIPv4(t *testing.T) {
	for _, a := range LANAddrs() {
		if !a.IP.Is4() || !a.IP.IsPrivate() {
			t.Errorf("unexpected address %v on %s", a.IP, a.Interface)
		}
	}
}
