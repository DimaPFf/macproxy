package macproxy

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HTTP-прокси поверх SOCKS5-туннеля: «тупой форвард», всё через туннель.
// Нужен инструментам, которые не понимают socks5h:// в переменных окружения
// (Bun/OpenCode бросает UnsupportedProxyProtocol). DNS остаётся на стороне VPS:
// SOCKS5 CONNECT передаёт имя хоста (ATYP=domain), как socks5h.

const socksDialTimeout = 15 * time.Second

// dialSOCKS5 — соединяется с host:port через SOCKS5-сервер socksAddr (no-auth).
func dialSOCKS5(socksAddr, host string, port int) (net.Conn, error) {
	c, err := net.DialTimeout("tcp", socksAddr, socksDialTimeout)
	if err != nil {
		return nil, fmt.Errorf("socks5 %s: %w", socksAddr, err)
	}
	if err := c.SetDeadline(time.Now().Add(socksDialTimeout)); err != nil {
		c.Close()
		return nil, err
	}
	// handshake: VER=5, 1 метод, no-auth (0x00)
	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		c.Close()
		return nil, err
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(c, method); err != nil {
		c.Close()
		return nil, err
	}
	if method[0] != 0x05 || method[1] != 0x00 {
		c.Close()
		return nil, fmt.Errorf("socks5: сервер не принял no-auth (ответ %x)", method)
	}
	// запрос: VER CMD=CONNECT RSV ATYP=domain LEN HOST PORT
	if host == "" || len(host) > 255 || port <= 0 || port > 65535 {
		c.Close()
		return nil, fmt.Errorf("socks5: некорректная цель %s:%d", host, port)
	}
	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00, 0x03, byte(len(host)))
	req = append(req, host...)
	req = append(req, byte(port>>8), byte(port))
	if _, err := c.Write(req); err != nil {
		c.Close()
		return nil, err
	}
	// ответ: VER REP RSV ATYP BND.ADDR BND.PORT
	head := make([]byte, 4)
	if _, err := io.ReadFull(c, head); err != nil {
		c.Close()
		return nil, err
	}
	if head[0] != 0x05 {
		c.Close()
		return nil, fmt.Errorf("socks5: неверная версия ответа %d", head[0])
	}
	if head[1] != 0x00 {
		c.Close()
		return nil, fmt.Errorf("socks5: CONNECT %s:%d отклонён (код %d)", host, port, head[1])
	}
	var skip int
	switch head[3] {
	case 0x01: // IPv4
		skip = 4
	case 0x03: // домен
		l := make([]byte, 1)
		if _, err := io.ReadFull(c, l); err != nil {
			c.Close()
			return nil, err
		}
		skip = int(l[0])
	case 0x04: // IPv6
		skip = 16
	default:
		c.Close()
		return nil, fmt.Errorf("socks5: неизвестный ATYP %d", head[3])
	}
	if _, err := io.ReadFull(c, make([]byte, skip+2)); err != nil {
		c.Close()
		return nil, err
	}
	if err := c.SetDeadline(time.Time{}); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// httpProxy — обработчик HTTP-прокси: CONNECT и absolute-form, всё через SOCKS5.
// flows — реестр мониторинга (nil → без учёта потоков): домен известен из
// CONNECT/запроса, маршрут всегда tunnel (спека: docs/monitor-spec.md, шаг 4).
type httpProxy struct {
	socksAddr string
	flows     *FlowRegistry
}

func (p *httpProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
		return
	}
	p.handleHTTP(w, r)
}

func splitHostPort(hostport string, defaultPort int) (string, int, error) {
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		// CONNECT без порта — считаем defaultPort
		host = hostport
		portStr = strconv.Itoa(defaultPort)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("некорректный порт в %q", hostport)
	}
	return host, port, nil
}

// isLoopbackHost — служебные/локальные цели (health, PAC и т.п.) в реестр
// не попадают.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// srcPortFromRemoteAddr — локальный порт клиента (для lsof-резолвера);
// не разобрались — 0 (приложение останется неизвестным, без падений).
func srcPortFromRemoteAddr(remoteAddr string) int {
	_, portStr, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

func (p *httpProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	host, port, err := splitHostPort(r.Host, 443)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	up, err := dialSOCKS5(p.socksAddr, host, port)
	if err != nil {
		// dial не удался — поток не регистрируем
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	// учёт потока: домен из CONNECT, байты считаются на обёртке upstream
	// (всё, что клиент отправил, проходит через Write вверх, всё ответное —
	// через Read вниз); Close обёртки идемпотентен — двойного Close нет.
	if p.flows != nil && !isLoopbackHost(host) {
		h := p.flows.Start(FlowInfo{
			Domain:  host,
			Address: net.JoinHostPort(host, strconv.Itoa(port)),
			Route:   RouteTunnel,
			SrcPort: srcPortFromRemoteAddr(r.RemoteAddr),
		})
		up = h.WrapConn(up)
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "hijack не поддерживается", http.StatusInternalServerError)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		client.Close()
		up.Close()
		return
	}
	go pipe(client, up)
}

// pipe — слепо копирует байты в обе стороны; первое завершение закрывает оба конца.
// Коннекты могут быть обёрнутами (countingConn): Close идемпотентен.
func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() { io.Copy(a, b); done <- struct{}{} }()
	go func() { io.Copy(b, a); done <- struct{}{} }()
	<-done
	a.Close()
	b.Close()
	<-done
}

func (p *httpProxy) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || !r.URL.IsAbs() {
		http.Error(w, "ожидался absolute-form URI (http://...)", http.StatusBadRequest)
		return
	}
	host, port, err := splitHostPort(r.URL.Host, 80)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// учёт потока: домен известен из запроса; соединение(я) транспорта
	// оборачиваем в DialContext — байты тела/ответа считаются на conn.
	// Хендлы закрываем в конце обработки запроса (Close идемпотентен,
	// транспорт мог закрыть conn раньше).
	accounting := &proxyAccounting{flows: p.flows}
	if isLoopbackHost(host) {
		accounting.flows = nil // служебные/локальные запросы не регистрируем
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h, pt, err := splitHostPort(addr, port)
			if err != nil {
				return nil, err
			}
			c, err := dialSOCKS5(p.socksAddr, h, pt)
			if err != nil {
				return nil, err // dial не удался — поток не регистрируем
			}
			return accounting.wrapConn(host, port, r, c), nil
		},
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()
	defer accounting.close()

	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.URL.Scheme = "http"
	out.URL.Host = net.JoinHostPort(host, strconv.Itoa(port))
	// hop-by-hop заголовки не форвардим
	for _, h := range []string{"Connection", "Proxy-Connection", "Keep-Alive",
		"Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"} {
		out.Header.Del(h)
	}
	resp, err := tr.RoundTrip(out)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vv := range resp.Header {
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// proxyAccounting — учёт потоков одного запроса handleHTTP: соединения,
// созданные транспортом, регистрируются и оборачиваются счётчиками.
type proxyAccounting struct {
	flows *FlowRegistry // nil → без учёта
	mu    sync.Mutex
	open  []*FlowHandle
}

// wrapConn — регистрирует поток (если ещё не) и оборачивает conn.
// При DisableKeepAlives соединение одно на запрос; повторные dial (если
// транспорт вдруг пересоединился) дают отдельный поток — тоже корректно.
func (a *proxyAccounting) wrapConn(host string, port int, r *http.Request, c net.Conn) net.Conn {
	if a.flows == nil {
		return c
	}
	h := a.flows.Start(FlowInfo{
		Domain:  host,
		Address: net.JoinHostPort(host, strconv.Itoa(port)),
		Route:   RouteTunnel,
		SrcPort: srcPortFromRemoteAddr(r.RemoteAddr),
	})
	a.mu.Lock()
	a.open = append(a.open, h)
	a.mu.Unlock()
	return h.WrapConn(c)
}

// close — закрывает учтённые потоки по завершении обработки запроса
// (идемпотентно: транспорт мог закрыть conn раньше).
func (a *proxyAccounting) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, h := range a.open {
		h.Close()
	}
	a.open = nil
}

// serveHTTPProxy — поднимает HTTP-прокси на 127.0.0.1:HTTPPort (блокирует).
// Здесь же — API мониторинга PAC-режима на 127.0.0.1:8767 (coverage
// proxy-only): падение API проксирование не прерывает.
func serveHTTPProxy(cfg *Config) error {
	addr := fmt.Sprintf("127.0.0.1:%d", cfg.HTTPPort)
	socksAddr := fmt.Sprintf("127.0.0.1:%d", cfg.SocksPort)
	flows := newFlowRegistry()
	startMonitorAPI(cfg, monitorOptions{
		port:     monitorPortServe,
		mode:     monitorModeServe,
		coverage: coverageProxyOnly,
		reg:      flows,
	})
	srv := &http.Server{
		Addr:              addr,
		Handler:           &httpProxy{socksAddr: socksAddr, flows: flows},
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("macproxy http-proxy: %s → socks5 %s (всё через туннель)", addr, socksAddr)
	return srv.ListenAndServe()
}
