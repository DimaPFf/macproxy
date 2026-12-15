package macproxy

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/miekg/dns"
	"github.com/xjasonlyu/tun2socks/v2/metadata"
	"github.com/xjasonlyu/tun2socks/v2/proxy"
)

// splitProxy — proxy.Proxy для tun2socks: решает, куда отправить соединение.
// TCP: direct-IP (ru) и приватные адреса → напрямую (host-маршрут + LAN-исключения),
// остальное → SOCKS5. UDP:53 → DNS-форвардер (UDP через ssh невозможен);
// прочий UDP → напрямую только для direct-адресов (роутится хостовым маршрутом),
// остальной дропается: браузеры уйдут в TCP через туннель.
type splitProxy struct {
	socksAddr string
	fwd       *dnsForwarder
	direct    *directIPTable
	routeOK   func(ip string) bool // есть ли host-маршрут до ip (nil → не проверять)
	flows     *FlowRegistry        // учёт потоков для мониторинга (nil → не учитываем)
}

// registerSplitProxy регистрирует схему macproxy:// в tun2socks.
func registerSplitProxy(sp *splitProxy) {
	proxy.RegisterProtocol("macproxy", func(*url.URL) (proxy.Proxy, error) { return sp, nil })
}

func (p *splitProxy) DialContext(ctx context.Context, md *metadata.Metadata) (net.Conn, error) {
	// DNS-over-TCP к захардкоженным резолверам — на наш локальный DNS-сервер.
	// Служебный DNS-трафик в таблицу потоков не попадает.
	if md.DstPort == dnsPort {
		return net.DialTimeout("tcp", net.JoinHostPort(tunLocalAddr, "53"), socksDialTimeout)
	}
	ap := md.DestinationAddrPort()
	var route Route
	var conn net.Conn
	var err error
	if p.isDirectDest(ap.Addr()) {
		route = RouteDirect
		conn, err = dialDirect(ctx, "tcp", ap.String())
	} else {
		route = RouteTunnel
		conn, err = dialSOCKS5(p.socksAddr, ap.Addr().String(), int(ap.Port()))
	}
	if err != nil {
		return nil, err // при ошибке dial поток не регистрируем
	}
	if p.flows != nil {
		conn = p.flows.startConn(FlowInfo{
			Address: ap.String(),
			Route:   route,
			SrcPort: int(md.SrcPort), // локальный порт клиента — процесс найдём в шаге 2
		}, conn)
	}
	return conn, nil
}

func (p *splitProxy) DialUDP(md *metadata.Metadata) (net.PacketConn, error) {
	// DNS-запросы в локальный форвардер — служебные, не учитываем.
	if md.DstPort == dnsPort {
		return newDNSPacketConn(p.fwd.resolve, md.UDPAddr()), nil
	}
	// Не-direct UDP через ssh невозможен (нет UDP ASSOCIATE), а без host-маршрута
	// прямой диал замкнулся бы в utun. Дропаем: QUIC отвалится → TCP через туннель.
	// Дропнутый UDP в таблицу потоков не попадает.
	if !p.isDirectDest(md.DstIP) {
		return nil, fmt.Errorf("udp %s: нет прямого маршрута (UDP через туннель недоступен)", md.DestinationAddress())
	}
	c, err := dialDirect(context.Background(), "udp", md.DestinationAddress())
	if err != nil {
		return nil, err
	}
	if p.flows != nil {
		return p.flows.startPacketConn(FlowInfo{
			Address: md.DestinationAddress(),
			Route:   RouteDirect,
			SrcPort: int(md.SrcPort),
		}, c.(*net.UDPConn)), nil
	}
	return c.(*net.UDPConn), nil
}

func (p *splitProxy) isDirectDest(ip netip.Addr) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	if !p.direct.has(ip.String()) {
		return false
	}
	return p.routeOK == nil || p.routeOK(ip.String())
}

// ---- прямой доступ мимо TUN ----

// dialDirect — обычный диал: прямой адрес уже покрыт host-маршрутом /32
// через физический шлюз (или LAN-исключением). IP_BOUND_IF не используем:
// при активных /1 через utun он даёт ENETUNREACH.
func dialDirect(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: socksDialTimeout}
	return d.DialContext(ctx, network, addr)
}

// ---- UDP:53 движка → DNS-форвардер ----

// dnsPacketConn — in-memory net.PacketConn для перехваченного UDP:53.
// WriteTo парсит запрос и асинхронно резолвит; ReadFrom отдаёт ответ.
// Адрес ответа обязан совпадать с исходной целью (symmetric NAT в tun2socks).
type dnsPacketConn struct {
	resolve func(*dns.Msg) *dns.Msg
	dst     *net.UDPAddr
	respCh  chan []byte
	closed  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	rdl     time.Time
}

func newDNSPacketConn(resolve func(*dns.Msg) *dns.Msg, dst *net.UDPAddr) *dnsPacketConn {
	return &dnsPacketConn{
		resolve: resolve,
		dst:     dst,
		respCh:  make(chan []byte, 16),
		closed:  make(chan struct{}),
	}
}

func (c *dnsPacketConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}
	req := new(dns.Msg)
	if err := req.Unpack(b); err != nil {
		return len(b), nil // не DNS — молча дропаем
	}
	go func() {
		packed, err := c.resolve(req).Pack()
		if err != nil {
			return
		}
		select {
		case c.respCh <- packed:
		case <-c.closed:
		}
	}()
	return len(b), nil
}

func (c *dnsPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case <-c.closed:
		return 0, nil, net.ErrClosed
	default:
	}
	c.mu.Lock()
	dl := c.rdl
	c.mu.Unlock()
	var timeout <-chan time.Time
	if !dl.IsZero() {
		d := time.Until(dl)
		if d <= 0 {
			return 0, nil, os.ErrDeadlineExceeded
		}
		timeout = time.After(d)
	}
	select {
	case b := <-c.respCh:
		return copy(p, b), c.dst, nil
	case <-c.closed:
		return 0, nil, net.ErrClosed
	case <-timeout:
		return 0, nil, os.ErrDeadlineExceeded
	}
}

func (c *dnsPacketConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *dnsPacketConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.ParseIP(tunLocalAddr), Port: dnsPort}
}

func (c *dnsPacketConn) SetDeadline(t time.Time) error      { return c.SetReadDeadline(t) }
func (c *dnsPacketConn) SetWriteDeadline(t time.Time) error { return nil }

func (c *dnsPacketConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rdl = t
	c.mu.Unlock()
	return nil
}
