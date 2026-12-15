package macproxy

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

// DNS-форвардер TUN-режима (спека: docs/vpn-spec.md, шаг 3).
//
// OpenSSH ssh -D НЕ поддерживает UDP ASSOCIATE (проверено зондом), поэтому
// UDP через туннель невозможен. DNS решаем так:
//   - системный DNS переключаем на 198.18.0.1 (адрес utun) — пакеты к нему
//     доставляются локально, мимо движка; слушаем UDP+TCP :53;
//   - движок перехватывает UDP:53 к захардкоженным резолверам (1.1.1.1 и т.п.)
//     и отдаёт их сюда же (dnsPacketConn в splitproxy.go);
//   - ru-зоны/direct-domains резолвятся НАПРЯМУЮ через исходные системные
//     резолверы (IP_BOUND_IF), их A/AAAA попадают в directIPTable;
//   - остальное — DNS-over-TCP через SOCKS5-туннель (TCP через ssh работает).
//
// 198.18.0.1 вместо 1.1.1.1 как системный DNS: Chrome не апгрейдит неизвестный
// резолвер в DoH автоматически, а DoH к 1.1.1.1 ушёл бы мимо сплита.

const (
	dnsPort       = 53
	dnsTimeout    = 5 * time.Second
	directDNSTTL  = 2 * time.Second
	fallbackRUdns = "77.88.8.8" // Yandex DNS (RU) — запасной для прямого резолва
)

var tunnelResolvers = []string{"1.1.1.1", "8.8.8.8"}

type dnsKey struct {
	name   string // lower, с точкой на конце (как в dns.Msg)
	qtype  uint16
	qclass uint16
}

type dnsEntry struct {
	msg    *dns.Msg
	expiry time.Time
}

type dnsForwarder struct {
	rules     *splitRules
	direct    *directIPTable
	socksAddr string
	resolvers []string        // резолверы для прямого (ru) резолва: местные DHCP → исходные → fallback
	onDirect  func(ip string) // вызывается для каждого выученного direct-IP (host-маршрут)

	// подменяемы в тестах
	queryDirect func(ctx context.Context, req *dns.Msg, server string) (*dns.Msg, error)
	queryTunnel func(req *dns.Msg, server string) (*dns.Msg, error)

	mu    sync.Mutex
	cache map[dnsKey]dnsEntry
	// кэш «IP → домен» (A/AAAA из ответов) для мониторинга потоков:
	// домен в снимке резолвится по IP адреса назначения на момент снимка
	domains map[string]domainEntry
}

func newDNSForwarder(cfg *Config, table *directIPTable, resolvers []string) *dnsForwarder {
	f := &dnsForwarder{
		rules:     newSplitRules(cfg),
		direct:    table,
		socksAddr: fmt.Sprintf("127.0.0.1:%d", cfg.SocksPort),
		resolvers: resolvers,
		cache:     map[dnsKey]dnsEntry{},
		domains:   map[string]domainEntry{},
	}
	f.queryDirect = func(ctx context.Context, req *dns.Msg, server string) (*dns.Msg, error) {
		return directExchange(ctx, req, server)
	}
	f.queryTunnel = func(req *dns.Msg, server string) (*dns.Msg, error) {
		return dnsOverSOCKS(f.socksAddr, server, req)
	}
	return f
}

// resolve — ответ на DNS-запрос: кэш → прямое/туннельное разрешение → кэш.
func (f *dnsForwarder) resolve(req *dns.Msg) *dns.Msg {
	if len(req.Question) == 0 {
		return dnsServfail(req)
	}
	q := req.Question[0]
	key := dnsKey{strings.ToLower(q.Name), q.Qtype, q.Qclass}

	f.mu.Lock()
	if e, ok := f.cache[key]; ok && time.Now().Before(e.expiry) {
		f.mu.Unlock()
		m := e.msg.Copy()
		m.Id = req.Id
		return m
	}
	f.mu.Unlock()

	var resp *dns.Msg
	if f.rules.isDirect(q.Name) {
		resp = f.resolveDirect(req)
		if resp != nil {
			f.learnDirect(resp)
		}
	} else {
		resp = f.resolveTunnel(req)
	}
	if resp == nil {
		return dnsServfail(req)
	}
	f.learnDomains(resp)

	f.mu.Lock()
	if len(f.cache) > 4096 {
		f.cache = map[dnsKey]dnsEntry{} // грубый сброс вместо LRU
	}
	f.cache[key] = dnsEntry{msg: resp.Copy(), expiry: time.Now().Add(clampTTL(minMsgTTL(resp)))}
	f.mu.Unlock()

	resp.Id = req.Id
	return resp
}

// resolveDirect — ru-имя через местные резолверы, напрямую.
func (f *dnsForwarder) resolveDirect(req *dns.Msg) *dns.Msg {
	servers := f.resolvers
	if len(servers) == 0 {
		servers = []string{fallbackRUdns}
	}
	var lastErr error
	lastServer := ""
	for _, s := range servers {
		ctx, cancel := context.WithTimeout(context.Background(), dnsTimeout)
		resp, err := f.queryDirect(ctx, req, s)
		cancel()
		if err == nil && resp != nil {
			return resp
		}
		lastErr, lastServer = err, s
	}
	log.Printf("dns: прямой резолв %s не удался (%s: %v)", req.Question[0].Name, lastServer, lastErr)
	return nil
}

// resolveTunnel — DNS-over-TCP через SOCKS5 (UDP через ssh невозможен).
func (f *dnsForwarder) resolveTunnel(req *dns.Msg) *dns.Msg {
	for _, s := range tunnelResolvers {
		resp, err := f.queryTunnel(req, s)
		if err == nil && resp != nil {
			return resp
		}
	}
	log.Printf("dns: туннельный резолв %s не удался", req.Question[0].Name)
	return nil
}

// domainEntry — запись кэша «IP → домен» (для снимка потоков).
type domainEntry struct {
	name   string // нормализованное: lowercase, без завершающей точки
	expiry time.Time
}

// Границы TTL кэша доменов: при отсутствии TTL в ответе — дефолт 300с.
const (
	domainTTLMin     = 10 * time.Second
	domainTTLMax     = 24 * time.Hour
	domainTTLDefault = 300 * time.Second
)

// learnDomains — A/AAAA из ответа (прямого и туннельного) в кэш «IP → домен».
func (f *dnsForwarder) learnDomains(resp *dns.Msg) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, rr := range resp.Answer {
		var ip string
		switch r := rr.(type) {
		case *dns.A:
			ip = r.A.String()
		case *dns.AAAA:
			ip = r.AAAA.String()
		default:
			continue
		}
		name := strings.ToLower(strings.TrimSuffix(rr.Header().Name, "."))
		if name == "" {
			continue
		}
		ttl := time.Duration(rr.Header().Ttl) * time.Second
		if ttl <= 0 {
			ttl = domainTTLDefault
		}
		if ttl < domainTTLMin {
			ttl = domainTTLMin
		}
		if ttl > domainTTLMax {
			ttl = domainTTLMax
		}
		if len(f.domains) > 8192 {
			f.domains = map[string]domainEntry{} // грубый сброс, как в основном кэше
		}
		f.domains[ip] = domainEntry{name: name, expiry: time.Now().Add(ttl)}
	}
}

// LookupDomain — домен по IP из DNS-кэша; "" — если неизвестен/истёк.
func (f *dnsForwarder) LookupDomain(ip string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.domains[ip]
	if !ok || time.Now().After(e.expiry) {
		return ""
	}
	return e.name
}

// learnDirect — A/AAAA прямых ответов в таблицу direct-IP.
func (f *dnsForwarder) learnDirect(resp *dns.Msg) {
	for _, rr := range resp.Answer {
		ttl := clampTTL(time.Duration(rr.Header().Ttl) * time.Second)
		switch r := rr.(type) {
		case *dns.A:
			ip := r.A.String()
			f.direct.add(ip, ttl)
			if f.onDirect != nil {
				f.onDirect(ip)
			}
		case *dns.AAAA:
			f.direct.add(r.AAAA.String(), ttl)
		}
	}
}

func dnsServfail(req *dns.Msg) *dns.Msg {
	m := new(dns.Msg)
	m.SetRcode(req, dns.RcodeServerFailure)
	return m
}

// minMsgTTL — минимальный TTL ответа; негативные ответы кэшируем на 60с.
func minMsgTTL(m *dns.Msg) time.Duration {
	min := uint32(0)
	for _, rr := range append(append([]dns.RR{}, m.Answer...), m.Ns...) {
		t := rr.Header().Ttl
		if min == 0 || t < min {
			min = t
		}
	}
	if min == 0 {
		return directTTLMin
	}
	return time.Duration(min) * time.Second
}

// directExchange — UDP-запрос к резолверу напрямую (маршрут к резолверу уже стоит),
// при truncated — повтор по TCP.
func directExchange(ctx context.Context, req *dns.Msg, server string) (*dns.Msg, error) {
	addr := net.JoinHostPort(server, "53")
	c := &dns.Client{
		Net:     "udp",
		Timeout: directDNSTTL,
		UDPSize: 4096,
	}
	resp, _, err := c.ExchangeContext(ctx, req, addr)
	if err != nil {
		return nil, err
	}
	if resp.Truncated {
		c.Net = "tcp"
		resp, _, err = c.ExchangeContext(ctx, req, addr)
	}
	return resp, err
}

// dnsOverSOCKS — DNS-over-TCP через SOCKS5-туннель: 2-байтовый префикс длины.
func dnsOverSOCKS(socksAddr, server string, req *dns.Msg) (*dns.Msg, error) {
	c, err := dialSOCKS5(socksAddr, server, dnsPort)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(dnsTimeout)); err != nil {
		return nil, err
	}
	packed, err := req.Pack()
	if err != nil {
		return nil, err
	}
	var head [2]byte
	binary.BigEndian.PutUint16(head[:], uint16(len(packed)))
	if _, err := c.Write(append(head[:], packed...)); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(c, head[:]); err != nil {
		return nil, err
	}
	buf := make([]byte, int(binary.BigEndian.Uint16(head[:])))
	if _, err := io.ReadFull(c, buf); err != nil {
		return nil, err
	}
	resp := new(dns.Msg)
	if err := resp.Unpack(buf); err != nil {
		return nil, err
	}
	return resp, nil
}

// ---- системный DNS: сохранение/переключение/восстановление ----

// getSystemDNS — явно заданные DNS сервиса (networksetup). Пусто → DHCP.
func getSystemDNS(service string) []string {
	out, err := run("networksetup", "-getdnsservers", service)
	if err != nil {
		return nil
	}
	return parseGetDNS(out)
}

func parseGetDNS(out string) []string {
	var servers []string
	for _, line := range strings.Split(out, "\n") {
		if ip := net.ParseIP(strings.TrimSpace(line)); ip != nil {
			servers = append(servers, ip.String())
		}
	}
	return servers
}

// setSystemDNS — ставит DNS сервиса; пусто → "Empty" (вернуть DHCP).
func setSystemDNS(service string, servers []string) error {
	args := []string{"-setdnsservers", service}
	if len(servers) == 0 {
		args = append(args, "Empty")
	} else {
		args = append(args, servers...)
	}
	if out, err := run("networksetup", args...); err != nil {
		return fmt.Errorf("networksetup %v: %v\n%s", args, err, out)
	}
	return nil
}

// scutilResolvers — действующие резолверы (включая DHCP), первый resolver-блок.
func scutilResolvers() []string {
	out, err := run("scutil", "--dns")
	if err != nil {
		return nil
	}
	return parseScutilDNS(out)
}

func parseScutilDNS(out string) []string {
	var servers []string
	inFirst := false
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "resolver #") {
			if inFirst {
				break // второй блок — специальные резолверы (local и т.п.)
			}
			inFirst = true
			continue
		}
		if !inFirst {
			continue
		}
		if k, v, ok := strings.Cut(t, ":"); ok && strings.HasPrefix(k, "nameserver[") {
			ip := net.ParseIP(strings.TrimSpace(v))
			if ip == nil || ip.IsLoopback() || ip.String() == tunLocalAddr {
				continue
			}
			servers = append(servers, ip.String())
		}
	}
	return servers
}

// dhcpResolvers — местные DNS из DHCP-аренды интерфейса (роутер/провайдер).
// Важно, когда системный DNS прописан вручную (например, 1.1.1.1): для ru
// нужен именно местный резолвер, а не 1.1.1.1, который в РФ часто режется.
func dhcpResolvers(iface string) []string {
	out, err := run("ipconfig", "getpacket", iface)
	if err != nil {
		return nil
	}
	return parseDHCPDNS(out)
}

func parseDHCPDNS(out string) []string {
	var servers []string
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || !strings.Contains(k, "domain_name_server") {
			continue
		}
		v = strings.Trim(v, " {}\t")
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '{' || r == '}' }) {
			if ip := net.ParseIP(part); ip != nil {
				servers = append(servers, ip.String())
			}
		}
	}
	return servers
}

// directResolverChain — порядок резолверов для прямого (ru) резолва:
// местные DHCP → исходные системные (если отличаются) → fallback 77.88.8.8.
func directResolverChain(orig []string, iface string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(list []string) {
		for _, s := range list {
			ip := net.ParseIP(strings.TrimSpace(s))
			if ip == nil || ip.IsLoopback() || ip.String() == tunLocalAddr {
				continue
			}
			n := ip.String()
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	add(dhcpResolvers(iface))
	add(orig)
	add([]string{fallbackRUdns})
	return out
}

func flushDNSCache() {
	_, _ = run("dscacheutil", "-flushcache")
	_, _ = run("killall", "-HUP", "mDNSResponder")
}

// saveDNSState — исходные DNS в файл: восстановление после краша (шаг 4).
func saveDNSState(dir string, servers []string) error {
	content := "Empty\n"
	if len(servers) > 0 {
		content = strings.Join(servers, "\n") + "\n"
	}
	return WriteFilePerm(filepath.Join(dir, "vpn-dns.orig"), []byte(content), 0o644)
}

// ---- локальные DNS-серверы на адресе utun ----

type dnsServers struct {
	udp, tcp *dns.Server
}

// startDNSServers слушает UDP+TCP на 198.18.0.1:53 (адрес уже назначен utun).
// Ошибки bind возвращаются синхронно (листнеры создаём до ActivateAndServe).
func startDNSServers(f *dnsForwarder) (*dnsServers, error) {
	addr := net.JoinHostPort(tunLocalAddr, "53")
	h := dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		_ = w.WriteMsg(f.resolve(req))
	})
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("dns udp %s: %w", addr, err)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		pc.Close()
		return nil, fmt.Errorf("dns tcp %s: %w", addr, err)
	}
	s := &dnsServers{
		udp: &dns.Server{PacketConn: pc, Net: "udp", Handler: h},
		tcp: &dns.Server{Listener: l, Net: "tcp", Handler: h},
	}
	go func() { _ = s.udp.ActivateAndServe() }()
	go func() { _ = s.tcp.ActivateAndServe() }()
	return s, nil
}

func (s *dnsServers) stop() {
	_ = s.udp.Shutdown()
	_ = s.tcp.Shutdown()
}
