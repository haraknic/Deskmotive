// Package discovery announces the host on the LAN via multicast DNS, so the
// viewer can type http://deskmotive.local:7777 instead of an IP address.
// Linux Mint (Avahi), macOS, iOS and Windows 10+ all resolve .local names.
package discovery

import (
	"io"
	"log"
	"net"
	"strings"

	"github.com/hashicorp/mdns"
)

// Hostname is the name announced on the network.
const Hostname = "deskmotive"

// Announcer stops the announcement when closed.
type Announcer struct{ srv *mdns.Server }

// Announce publishes <Hostname>.local and an _http._tcp service record.
func Announce(port int, ips []net.IP, version string) (*Announcer, error) {
	if len(ips) == 0 {
		return nil, nil
	}
	svc, err := mdns.NewMDNSService(
		"Deskmotive", "_http._tcp", "local.", Hostname+".local.", port, ips,
		[]string{"app=deskmotive", "version=" + strings.TrimPrefix(version, "v"), "path=/"},
	)
	if err != nil {
		return nil, err
	}
	srv, err := mdns.NewServer(&mdns.Config{Zone: svc, Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		return nil, err
	}
	return &Announcer{srv: srv}, nil
}

// Close stops answering queries.
func (a *Announcer) Close() error {
	if a == nil || a.srv == nil {
		return nil
	}
	return a.srv.Shutdown()
}
