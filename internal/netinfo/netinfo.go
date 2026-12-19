// Package netinfo finds the LAN addresses a viewer can reach the host on.
package netinfo

import (
	"net"
	"net/netip"
	"sort"
	"strings"
)

// Addr is a candidate IPv4 address on a local interface.
type Addr struct {
	IP        netip.Addr `json:"ip"`
	Interface string     `json:"interface"`
	Score     int        `json:"-"`
}

// virtualHints mark adapters (VMs, containers, VPN tunnels) that are rarely
// the one the laptop on the same router can reach.
var virtualHints = []string{
	"vethernet", "virtual", "vmware", "vbox", "virtualbox", "docker",
	"wsl", "hyper-v", "loopback", "br-", "veth", "zerotier", "tailscale",
	"utun", "tun", "tap", "vpn", "mullvad", "wireguard", "wg", "nordlynx",
	"proton", "warp", "cloudflare", "hamachi", "radmin",
}

// LANAddrs lists private IPv4 addresses, best candidate first.
func LANAddrs() []Addr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	preferred := outboundIP()
	var out []Addr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			pfx, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := pfx.Addr()
			if !ip.Is4() || !ip.IsPrivate() {
				continue
			}
			out = append(out, Addr{IP: ip, Interface: iface.Name, Score: Score(ip, iface.Name, preferred)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// Score ranks an address: virtual and VPN adapters always lose (a VPN often
// owns the default route), then the default-route interface wins, then
// home-router ranges beat corporate ones.
func Score(ip netip.Addr, iface string, preferred netip.Addr) int {
	s := 0
	if preferred.IsValid() && ip == preferred {
		s += 100
	}
	b := ip.As4()
	switch {
	case b[0] == 192 && b[1] == 168:
		s += 30
	case b[0] == 10:
		s += 20
	case b[0] == 172:
		s += 10
	}
	name := strings.ToLower(iface)
	for _, h := range virtualHints {
		if strings.Contains(name, h) {
			s -= 500
			break
		}
	}
	return s
}

// outboundIP asks the routing table which local address would be used for
// LAN traffic. Connecting a UDP socket sends no packets.
func outboundIP() netip.Addr {
	conn, err := net.Dial("udp4", "192.168.0.1:9")
	if err != nil {
		return netip.Addr{}
	}
	defer conn.Close()
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		if ip, ok := netip.AddrFromSlice(ua.IP.To4()); ok {
			return ip
		}
	}
	return netip.Addr{}
}

// IsLoopbackHost reports whether a host or host:port string names this
// machine's loopback interface.
func IsLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
