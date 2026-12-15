package macproxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSOCKS5 — минимальный SOCKS5-сервер: no-auth handshake, парсит CONNECT,
// отвечает успехом и мостит соединение в targetAddr. Пишет запрошенные host:port.
func fakeSOCKS5(t *testing.T, targetAddr string) (addr string, gotHost func() string, gotPort func() int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var host string
	var port int
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				handshake := make([]byte, 3)
				if _, err := io.ReadFull(c, handshake); err != nil {
					return
				}
				if handshake[0] != 5 || handshake[2] != 0 {
					return
				}
				if _, err := c.Write([]byte{5, 0}); err != nil {
					return
				}
				head := make([]byte, 4)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				if head[0] != 5 || head[1] != 1 || head[3] != 3 {
					return
				}
				lb := make([]byte, 1)
				if _, err := io.ReadFull(c, lb); err != nil {
					return
				}
				hb := make([]byte, int(lb[0]))
				if _, err := io.ReadFull(c, hb); err != nil {
					return
				}
				pb := make([]byte, 2)
				if _, err := io.ReadFull(c, pb); err != nil {
					return
				}
				mu.Lock()
				host = string(hb)
				port = int(pb[0])<<8 | int(pb[1])
				mu.Unlock()
				// успех, BND.ADDR=0.0.0.0:0
				if _, err := c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
					return
				}
				up, err := net.Dial("tcp", targetAddr)
				if err != nil {
					return
				}
				defer up.Close()
				done := make(chan struct{}, 2)
				go func() { io.Copy(up, c); done <- struct{}{} }()
				go func() { io.Copy(c, up); done <- struct{}{} }()
				<-done
			}(c)
		}
	}()
	getHost := func() string { mu.Lock(); defer mu.Unlock(); return host }
	getPort := func() int { mu.Lock(); defer mu.Unlock(); return port }
	return l.Addr().String(), getHost, getPort
}

func TestDialSOCKS5(t *testing.T) {
	// echo-сервер как «цель» туннеля
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { io.Copy(c, c); c.Close() }(c)
		}
	}()
	socksAddr, gotHost, gotPort := fakeSOCKS5(t, echo.Addr().String())

	c, err := dialSOCKS5(socksAddr, "example.com", 443)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("эхо не вернулось: %q", buf)
	}
	if gotHost() != "example.com" || gotPort() != 443 {
		t.Fatalf("socks получил %s:%d, ожидался example.com:443", gotHost(), gotPort())
	}
}

func TestDialSOCKS5RejectsAuth(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.ReadFull(c, make([]byte, 3))
		c.Write([]byte{5, 0xFF}) // методов нет
	}()
	if _, err := dialSOCKS5(l.Addr().String(), "example.com", 443); err == nil {
		t.Fatal("ожидалась ошибка на отказе no-auth")
	}
}

func TestHTTPProxyConnect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok-connect")
	}))
	defer target.Close()
	socksAddr, gotHost, gotPort := fakeSOCKS5(t, target.Listener.Addr().String())
	proxy := httptest.NewServer(&httpProxy{socksAddr: socksAddr})
	defer proxy.Close()

	// сырой CONNECT, как его делает curl/Bun
	c, err := net.Dial("tcp", proxy.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("CONNECT: статус %d", resp.StatusCode)
	}
	// внутри туннеля говорим обычным HTTP (цель — httptest-сервер)
	fmt.Fprint(c, "GET / HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n")
	resp, err = http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok-connect" {
		t.Fatalf("тело через CONNECT: %q", body)
	}
	if gotHost() != "example.com" || gotPort() != 443 {
		t.Fatalf("socks получил %s:%d", gotHost(), gotPort())
	}
}

func TestHTTPProxyAbsoluteForm(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok-http")
	}))
	defer target.Close()
	socksAddr, _, _ := fakeSOCKS5(t, target.Listener.Addr().String())
	proxy := httptest.NewServer(&httpProxy{socksAddr: socksAddr})
	defer proxy.Close()

	pu, _ := url.Parse(proxy.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	resp, err := client.Get("http://example.com/some/path")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok-http" {
		t.Fatalf("тело через absolute-form: %q", body)
	}
}

func TestHTTPProxyBadGatewayWhenTunnelDown(t *testing.T) {
	// socks-порт закрыт → 502, а не паника/зависание
	proxy := httptest.NewServer(&httpProxy{socksAddr: "127.0.0.1:1"})
	defer proxy.Close()
	pu, _ := url.Parse(proxy.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	resp, err := client.Get("http://example.com/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("ожидался 502, got %d", resp.StatusCode)
	}
}

func TestConfigHTTPPort(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.HTTPPort != 8118 {
		t.Fatalf("дефолт HTTPPort = %d, ожидался 8118", cfg.HTTPPort)
	}
	cfg.Dir = t.TempDir()
	cfg.HTTPPort = 9999
	if err := SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(cfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.HTTPPort != 9999 {
		t.Fatalf("HTTP_PORT не пережил roundtrip: %d", loaded.HTTPPort)
	}
	block := EnvBlock(cfg)
	if !strings.Contains(block, "https_proxy=http://127.0.0.1:9999") ||
		!strings.Contains(block, "all_proxy=http://127.0.0.1:9999") {
		t.Fatalf("EnvBlock должен экспортировать http-прокси:\n%s", block)
	}
	if strings.Contains(block, "socks5h") {
		t.Fatalf("EnvBlock не должен содержать socks5h:\n%s", block)
	}
}

// ---- шаг 4: инструментирование прокси (реестр потоков) ----

// waitFor — опрос условия (потоки закрываются асинхронно, снимок догоняет).
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("условие не выполнилось за %v: %s", d, what)
}

// findFlow — поток с данным адресом из активных и недавних (nil — нет).
func findFlow(snap Snapshot, address string) *FlowView {
	for i := range snap.Active {
		if snap.Active[i].Address == address {
			return &snap.Active[i]
		}
	}
	for i := range snap.Recent {
		if snap.Recent[i].Address == address {
			return &snap.Recent[i]
		}
	}
	return nil
}

func TestHTTPProxyConnectRegistersFlow(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok-connect")
	}))
	defer target.Close()
	socksAddr, _, _ := fakeSOCKS5(t, target.Listener.Addr().String())
	reg := newFlowRegistry()
	proxy := httptest.NewServer(&httpProxy{socksAddr: socksAddr, flows: reg})
	defer proxy.Close()

	// сырой CONNECT, как в TestHTTPProxyConnect
	c, err := net.Dial("tcp", proxy.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT: %v %v", resp, err)
	}
	fmt.Fprint(c, "GET / HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n")
	resp, err = http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok-connect" {
		t.Fatalf("тело: %q", body)
	}

	// активный поток с байтами в обе стороны
	snap := reg.Snapshot()
	f := findFlow(snap, "example.com:443")
	if f == nil {
		t.Fatalf("поток не зарегистрирован: %+v", snap)
	}
	if f.Domain != "example.com" || string(f.Route) != "tunnel" {
		t.Fatalf("поток: %+v", f)
	}
	if f.SrcPort <= 0 {
		t.Fatalf("SrcPort не извлечён из RemoteAddr: %+v", f)
	}
	if f.BytesUp == 0 || f.BytesDown == 0 {
		t.Fatalf("байты не считаются: up=%d down=%d", f.BytesUp, f.BytesDown)
	}

	// после закрытия соединения поток уходит в recent
	c.Close()
	waitFor(t, 2*time.Second, "поток не ушёл в recent", func() bool {
		snap := reg.Snapshot()
		f := findFlow(snap, "example.com:443")
		return f != nil && f.ClosedAt != nil
	})
}

func TestHTTPProxyAbsoluteFormRegistersFlow(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok-http")
	}))
	defer target.Close()
	socksAddr, _, _ := fakeSOCKS5(t, target.Listener.Addr().String())
	reg := newFlowRegistry()
	proxy := httptest.NewServer(&httpProxy{socksAddr: socksAddr, flows: reg})
	defer proxy.Close()

	pu, _ := url.Parse(proxy.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	resp, err := client.Get("http://example.com/some/path")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	waitFor(t, 2*time.Second, "поток absolute-form не появился", func() bool {
		f := findFlow(reg.Snapshot(), "example.com:80")
		return f != nil && f.ClosedAt != nil
	})
	f := findFlow(reg.Snapshot(), "example.com:80")
	if f.Domain != "example.com" || string(f.Route) != "tunnel" {
		t.Fatalf("поток: %+v", f)
	}
	if f.SrcPort <= 0 {
		t.Fatalf("SrcPort не извлечён: %+v", f)
	}
	if f.BytesUp == 0 || f.BytesDown == 0 {
		t.Fatalf("байты не считаются: up=%d down=%d", f.BytesUp, f.BytesDown)
	}
}

func TestHTTPProxyLocalAndErrorsNotRegistered(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "local-ok")
	}))
	defer target.Close()
	socksAddr, _, _ := fakeSOCKS5(t, target.Listener.Addr().String())
	reg := newFlowRegistry()
	proxy := httptest.NewServer(&httpProxy{socksAddr: socksAddr, flows: reg})
	defer proxy.Close()
	pu, _ := url.Parse(proxy.URL)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}

	// локальная цель — не регистрируется
	resp, err := client.Get("http://" + target.Listener.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	// socks-порт закрыт → 502, поток не регистрируется
	deadProxy := httptest.NewServer(&httpProxy{socksAddr: "127.0.0.1:1", flows: reg})
	defer deadProxy.Close()
	dpu, _ := url.Parse(deadProxy.URL)
	deadClient := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(dpu)}}
	resp, err = deadClient.Get("http://example.com/")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	waitFor(t, 2*time.Second, "реестр не опустел", func() bool {
		snap := reg.Snapshot()
		return len(snap.Active) == 0 && len(snap.Recent) == 0
	})
}
