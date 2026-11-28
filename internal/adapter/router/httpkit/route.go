package httpkit

import (
	"net"
	"net/url"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

// RouteIP is the local address the system would use to reach the box at
// baseURL: this machine's address on the box's network. A UDP "connection"
// sends nothing: it only asks the routing table which interface and address
// go there. Zero when the box's host cannot be read or routed to.
//
// The phone (mobilecore) and the PC relay (`kergui serve --hub`, #137) both
// use it: the relay yields the box to the owner only once it knows its own
// address (#94).
func RouteIP(baseURL string) domain.IP {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return domain.IP{}
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	conn, err := net.Dial("udp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return domain.IP{}
	}
	defer func() { _ = conn.Close() }()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return domain.IP{}
	}
	ip, err := domain.ParseIP(addr.IP.String())
	if err != nil {
		return domain.IP{}
	}
	return ip
}
