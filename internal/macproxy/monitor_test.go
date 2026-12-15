package macproxy

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEnsureUIToken(t *testing.T) {
	dir := t.TempDir()
	tok, err := ensureUIToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 32 случайных байта hex → 64 символа
	if len(tok) != 64 {
		t.Fatalf("длина токена = %d, хочу 64 (32 байта hex)", len(tok))
	}
	if _, err := hex.DecodeString(tok); err != nil {
		t.Fatalf("токен не hex: %v", err)
	}
	b, err := os.ReadFile(uiTokenPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != tok {
		t.Fatal("в файле не тот токен")
	}
	if st, err := os.Stat(uiTokenPath(dir)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("права токена = %v, хочу 0600", st.Mode().Perm())
	}
	// повторный вызов — тот же токен (файл не перезаписывается)
	tok2, err := ensureUIToken(dir)
	if err != nil || tok2 != tok {
		t.Fatalf("повторный ensure вернул другой токен: %s", tok2)
	}
	// непустой существующий файл сохраняется
	if err := os.WriteFile(uiTokenPath(dir), []byte("existing-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tok3, err := ensureUIToken(dir)
	if err != nil || tok3 != "existing-token" {
		t.Fatalf("существующий токен затёрт: %q", tok3)
	}
}

// TestMonitorAuthAndFlows — health без токена; flows: 401 без/с неверным
// токеном, 200 с токеном в header и в query, форма JSON.
func TestMonitorAuthAndFlows(t *testing.T) {
	dir := t.TempDir()
	token, err := ensureUIToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	reg := newFlowRegistry()
	reg.Start(FlowInfo{Address: "142.250.185.14:443", Route: RouteTunnel})
	s := newMonitorServer(monitorModeTun, coverageAll, reg, func(ip string) string {
		if ip == "142.250.185.14" {
			return "youtube.com"
		}
		return ""
	}, nil)
	s.token = token
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	get := func(path string, header bool) (*http.Response, []byte) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if header {
			req.Header.Set("X-Macproxy-Token", token)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, body
	}

	cases := []struct {
		name string
		path string
		head bool
		want int
	}{
		{"health без токена", "/api/health", false, http.StatusOK},
		{"flows без токена", "/api/flows", false, http.StatusUnauthorized},
		{"flows с неверным токеном (query)", "/api/flows?token=bad", false, http.StatusUnauthorized},
		{"flows с токеном в header", "/api/flows", true, http.StatusOK},
		{"flows с токеном в query", "/api/flows?token=" + token, false, http.StatusOK},
	}
	for _, c := range cases {
		resp, _ := get(c.path, c.head)
		if resp.StatusCode != c.want {
			t.Fatalf("%s: HTTP %d, хочу %d", c.name, resp.StatusCode, c.want)
		}
	}

	// health-JSON
	_, body := get("/api/health", false)
	var h monitorHealth
	if err := json.Unmarshal(body, &h); err != nil {
		t.Fatalf("health не JSON: %v (%s)", err, body)
	}
	if !h.OK || h.Mode != "tun" || h.Coverage != "all" {
		t.Fatalf("health: %+v", h)
	}

	// форма снимка
	_, body = get("/api/flows", true)
	var snap Snapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatalf("flows не JSON: %v (%s)", err, body)
	}
	if snap.Mode != "tun" || snap.Coverage != "all" {
		t.Fatalf("снимок: mode=%s coverage=%s", snap.Mode, snap.Coverage)
	}
	if snap.GeneratedAt.IsZero() {
		t.Fatal("generatedAt пуст")
	}
	if len(snap.Active) != 1 || len(snap.Recent) != 0 {
		t.Fatalf("снимок: active=%d recent=%d", len(snap.Active), len(snap.Recent))
	}
	v := snap.Active[0]
	if v.Domain != "youtube.com" || v.Address != "142.250.185.14:443" || string(v.Route) != "tunnel" {
		t.Fatalf("поток: %+v", v)
	}
	if v.ClosedAt != nil {
		t.Fatal("у активного потока не должно быть closedAt")
	}
	if v.ID == "" {
		t.Fatal("id пуст")
	}
	// iconUrl на шаге 1 всегда опущен
	if strings.Contains(string(body), "iconUrl") {
		t.Fatal("iconUrl не должен присутствовать в снимке шага 1")
	}

	// закрытый поток → recent с closedAt; домен резолвится и там
	reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteDirect}).Close()
	_, body = get("/api/flows", true)
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Recent) != 1 || snap.Recent[0].ClosedAt == nil {
		t.Fatalf("recent: %+v", snap.Recent)
	}
}

func TestMonitorNoTokenFileFlows401(t *testing.T) {
	// токен прочитать не удалось ("" в сервере) — /api/flows всегда 401, health жив
	reg := newFlowRegistry()
	s := newMonitorServer(monitorModeTun, coverageAll, reg, nil, nil)
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/flows")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("HTTP %d, хочу 401", resp.StatusCode)
	}
	resp, err = http.Get(ts.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health: HTTP %d, хочу 200", resp.StatusCode)
	}
}

func TestFormatBytesRu(t *testing.T) {
	cases := []struct {
		n    uint64
		want string
	}{
		{0, "0 Б"},
		{512, "512 Б"},
		{1023, "1023 Б"},
		{1024, "1 КБ"},
		{1240, "1,2 КБ"},
		{12_400_000, "11,8 МБ"},
		{1 << 30, "1 ГБ"},
		{1 << 33, "8 ГБ"},
		{5_600_000_000, "5,2 ГБ"},
		{uint64(500) << 30, "500 ГБ"}, // свыше 1024 ГБ остаются в ГБ (спека: Б/КБ/МБ/ГБ)
	}
	for _, c := range cases {
		if got := formatBytesRu(c.n); got != c.want {
			t.Fatalf("formatBytesRu(%d) = %q, хочу %q", c.n, got, c.want)
		}
	}
}

func TestFormatDurationTable(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00:00"},
		{65 * time.Second, "00:01:05"},
		{3661 * time.Second, "01:01:01"},
		{100*time.Hour + 2*time.Minute, "100:02:00"},
		{-5 * time.Second, "00:00:00"},
	}
	for _, c := range cases {
		if got := formatDurationTable(c.d); got != c.want {
			t.Fatalf("formatDurationTable(%v) = %q, хочу %q", c.d, got, c.want)
		}
	}
}

func TestFindMonitorEngineAbsent(t *testing.T) {
	// проверяем на заведомо свободном порту: на машине может быть запущен
	// настоящий движок, слушающий 8766
	free := freePort(t)
	oldPorts := monitorPorts
	monitorPorts = []int{free}
	defer func() { monitorPorts = oldPorts }()
	if _, err := findMonitorEngine(); err == nil {
		t.Fatal("неактивный движок должен давать ошибку")
	} else if !strings.Contains(err.Error(), "движок не запущен") {
		t.Fatalf("непонятное сообщение: %v", err)
	} else if !strings.Contains(err.Error(), "macproxy serve") {
		t.Fatalf("в сообщении нет подсказки про PAC-режим: %v", err)
	}
}

// healthEngine — httptest-движок с живым /api/health (для выбора в CLI).
func healthEngine(t *testing.T, mode, coverage string) (port int) {
	t.Helper()
	s := newMonitorServer(mode, coverage, newFlowRegistry(), nil, nil)
	s.token = "tok"
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFindMonitorEnginePrefersTun(t *testing.T) {
	// оба движка живы — выбираем tun (8766 стоит первым)
	tun := healthEngine(t, monitorModeTun, coverageAll)
	serve := healthEngine(t, monitorModeServe, coverageProxyOnly)
	oldPorts := monitorPorts
	monitorPorts = []int{tun, serve}
	defer func() { monitorPorts = oldPorts }()
	port, err := findMonitorEngine()
	if err != nil {
		t.Fatal(err)
	}
	if port != tun {
		t.Fatalf("выбран порт %d, ожидался tun %d", port, tun)
	}
}

func TestFindMonitorEngineFallsBackToServe(t *testing.T) {
	// tun мёртв (заведомо свободный порт), serve жив — выбираем serve
	dead := freePort(t)
	serve := healthEngine(t, monitorModeServe, coverageProxyOnly)
	oldPorts := monitorPorts
	monitorPorts = []int{dead, serve}
	defer func() { monitorPorts = oldPorts }()
	port, err := findMonitorEngine()
	if err != nil {
		t.Fatal(err)
	}
	if port != serve {
		t.Fatalf("выбран порт %d, ожидался serve %d", port, serve)
	}
}

// captureStdout — перехват стандартного вывода для проверки таблицы/URL.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fnDone := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		fnDone <- string(b)
	}()
	fn()
	w.Close()
	return <-fnDone
}

func TestFlowsUsesSelectedEngine(t *testing.T) {
	dir := t.TempDir()
	token, err := ensureUIToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	reg := newFlowRegistry()
	reg.Start(FlowInfo{Domain: "example.com", Address: "93.184.216.34:443", Route: RouteTunnel, SrcPort: 52341})
	s := newMonitorServer(monitorModeTun, coverageAll, reg, nil, nil)
	s.token = token
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	port, _ := strconv.Atoi(u.Port())

	oldPorts := monitorPorts
	monitorPorts = []int{port}
	defer func() { monitorPorts = oldPorts }()

	cfg := DefaultConfig()
	cfg.Dir = dir
	out := captureStdout(t, func() {
		if err := Flows(cfg); err != nil {
			t.Errorf("flows: %v", err)
		}
	})
	if !strings.Contains(out, "example.com") || !strings.Contains(out, "93.184.216.34:443") {
		t.Fatalf("таблица не из выбранного движка:\n%s", out)
	}
	if !strings.Contains(out, "TUNNEL") {
		t.Fatalf("маршрут не в таблице:\n%s", out)
	}
}

func TestUIUsesSelectedEngine(t *testing.T) {
	dir := t.TempDir()
	if _, err := ensureUIToken(dir); err != nil {
		t.Fatal(err)
	}
	serve := healthEngine(t, monitorModeServe, coverageProxyOnly)
	oldPorts := monitorPorts
	monitorPorts = []int{serve}
	defer func() { monitorPorts = oldPorts }()

	cfg := DefaultConfig()
	cfg.Dir = dir
	var urlOut string
	out := captureStdout(t, func() {
		if err := UI(cfg, true); err != nil { // noOpen: только печатает URL
			t.Errorf("ui: %v", err)
		}
	})
	urlOut = strings.TrimSpace(out)
	want := fmt.Sprintf("http://127.0.0.1:%d/", serve)
	if !strings.HasPrefix(urlOut, want) || !strings.Contains(urlOut, "?token=") {
		t.Fatalf("URL не от выбранного движка: %q, хочу префикс %q", urlOut, want)
	}
}

// TestServeMonitorMode — API serve-движка: health отвечает mode http-proxy /
// coverage proxy-only, снимок содержит потоки прокси (спека, шаг 4).
func TestServeMonitorMode(t *testing.T) {
	reg := newFlowRegistry()
	h := reg.Start(FlowInfo{Domain: "example.com", Address: "example.com:443", Route: RouteTunnel, SrcPort: 52341})
	s := newMonitorServer(monitorModeServe, coverageProxyOnly, reg, nil, nil)
	s.token = "tok"
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var hv monitorHealth
	if err := json.NewDecoder(resp.Body).Decode(&hv); err != nil {
		t.Fatal(err)
	}
	if !hv.OK || hv.Mode != "http-proxy" || hv.Coverage != "proxy-only" {
		t.Fatalf("health serve-движка: %+v", hv)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/flows", nil)
	req.Header.Set("X-Macproxy-Token", "tok")
	resp, err = ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var snap Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	if snap.Mode != "http-proxy" || snap.Coverage != "proxy-only" {
		t.Fatalf("снимок serve-движка: mode=%s coverage=%s", snap.Mode, snap.Coverage)
	}
	if len(snap.Active) != 1 || snap.Active[0].Domain != "example.com" || snap.Active[0].Address != "example.com:443" {
		t.Fatalf("потоки прокси не в снимке: %+v", snap)
	}
	// закрытие потока → recent (как у tun-движка)
	h.Close()
	resp2, err := http.Get(ts.URL + "/api/flows?token=tok")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if err := json.NewDecoder(resp2.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Recent) != 1 || snap.Recent[0].ClosedAt == nil {
		t.Fatalf("recent serve-движка: %+v", snap.Recent)
	}
}

// TestStartMonitorAPIOptions — параметризованный запуск API: порт/mode/
// coverage берутся из опций (serve должен слушать свой порт с своим режимом).
func TestStartMonitorAPIOptions(t *testing.T) {
	dir := t.TempDir()
	port := freePort(t)
	cfg := DefaultConfig()
	cfg.Dir = dir
	reg := newFlowRegistry()
	reg.Start(FlowInfo{Domain: "example.com", Address: "example.com:443", Route: RouteTunnel})
	startMonitorAPI(cfg, monitorOptions{
		port:     port,
		mode:     monitorModeServe,
		coverage: coverageProxyOnly,
		reg:      reg,
	})

	health := func() (*monitorHealth, error) {
		resp, err := monitorHTTPClient.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var h monitorHealth
		if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
			return nil, err
		}
		return &h, nil
	}
	var h *monitorHealth
	waitFor(t, 3*time.Second, "API на выбранном порту не поднялся", func() bool {
		hh, err := health()
		if err != nil {
			return false
		}
		h = hh
		return true
	})
	if h == nil || !h.OK || h.Mode != "http-proxy" || h.Coverage != "proxy-only" {
		t.Fatalf("health параметризованного API: %+v", h)
	}
}

// freePort — порт, который прямо сейчас никем не занят.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestReadUITokenMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	if _, err := readUIToken(dir); err == nil {
		t.Fatal("отсутствие токена должно давать ошибку")
	}
}

// TestMonitorStreamSSE — SSE: 401 без токена; с токеном — заголовки event-stream,
// первое событие приходит сразу, дальше тик раз в секунду; отмена контекста
// завершает хендлер (ts.Close ждёт завершения обработчиков).
func TestMonitorStreamSSE(t *testing.T) {
	reg := newFlowRegistry()
	reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteTunnel})
	s := newMonitorServer(monitorModeTun, coverageAll, reg, nil, nil)
	s.token = "tok"
	ts := httptest.NewServer(s.handler())

	// без токена — 401
	resp, err := http.Get(ts.URL + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без токена: HTTP %d, хочу 401", resp.StatusCode)
	}
	resp.Body.Close()

	// с токеном в query (как EventSource)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/stream?token=tok", nil)
	resp, err = ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d, хочу 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q", cc)
	}

	// читаем два кадра: первый — сразу, второй — по таймеру (~1 c)
	r := bufio.NewReader(resp.Body)
	readEvent := func(d time.Duration) Snapshot {
		type result struct {
			snap Snapshot
			err  error
		}
		ch := make(chan result, 1)
		go func() {
			var sb strings.Builder
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					ch <- result{err: err}
					return
				}
				if line == "\n" {
					break // конец кадра SSE
				}
				sb.WriteString(line)
			}
			var snap Snapshot
			err := json.Unmarshal([]byte(strings.TrimPrefix(sb.String(), "data: ")), &snap)
			ch <- result{snap: snap, err: err}
		}()
		select {
		case res := <-ch:
			if res.err != nil {
				t.Fatalf("чтение события: %v", res.err)
			}
			return res.snap
		case <-time.After(d):
			t.Fatalf("событие не пришло за %v", d)
		}
		return Snapshot{}
	}
	snap := readEvent(5 * time.Second)
	if snap.Mode != "tun" || len(snap.Active) != 1 || snap.Active[0].Address != "1.2.3.4:443" {
		t.Fatalf("первый кадр: %+v", snap)
	}
	snap = readEvent(4 * time.Second)
	if len(snap.Active) != 1 {
		t.Fatalf("второй кадр: %+v", snap)
	}

	// отмена контекста → хендлер завершается (Close ждёт обработчики)
	cancel()
	done := make(chan struct{})
	go func() {
		ts.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("хендлер /api/stream не завершился после отмены контекста")
	}
}

// TestMonitorStaticServing — статика без токена: GET / отдаёт index.html,
// неизвестный путь — SPA-fallback на index.html, /api/* не перехватываются
// фронтендом (неизвестный API-путь — 404), /api/flows по-прежнему требует токен.
func TestMonitorStaticServing(t *testing.T) {
	reg := newFlowRegistry()
	s := newMonitorServer(monitorModeTun, coverageAll, reg, nil, nil)
	s.token = "tok"
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	get := func(path string) (*http.Response, string) {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, string(body)
	}

	resp, body := get("/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /: HTTP %d, хочу 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q, хочу text/html", ct)
	}
	if !strings.Contains(body, "macproxy") {
		t.Fatalf("index.html не тот: %q", body)
	}

	// SPA-fallback: неизвестный не-/api путь → index.html
	_, body = get("/some/spa/route")
	if !strings.Contains(body, "macproxy") {
		t.Fatalf("SPA-fallback не отдал index.html: %q", body)
	}

	// /api/unknown — не 200 и не index.html
	resp, body = get("/api/unknown")
	if resp.StatusCode == http.StatusOK || strings.Contains(body, "macproxy") {
		t.Fatalf("/api/unknown отдал index.html: HTTP %d %q", resp.StatusCode, body)
	}

	// защищённый API не сломался
	resp, _ = get("/api/flows")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/api/flows без токена: HTTP %d, хочу 401", resp.StatusCode)
	}
}

// TestMonitorSnapshotFillsProcesses — snapshot() заполняет PID/App по
// SrcPort через резолвер; без резолвера — нули; SrcPort/BundleDir не
// попадают в JSON.
func TestMonitorSnapshotFillsProcesses(t *testing.T) {
	reg := newFlowRegistry()
	reg.Start(FlowInfo{Address: "93.184.216.34:443", Route: RouteTunnel, SrcPort: 61113})
	reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteDirect, SrcPort: 0}) // без порта

	lsofOut := "p2557\ncssh\nf4\nn192.168.3.7:61113->149.33.55.127:22\n"
	psOut := " 2557 /Applications/Telegram.app/Contents/MacOS/Telegram\n"
	procs := newFakeResolver(lsofOut, psOut, time.Hour)

	s := newMonitorServer(monitorModeTun, coverageAll, reg, nil, procs)
	snap := s.snapshot()
	if len(snap.Active) != 2 {
		t.Fatalf("active=%d, хочу 2", len(snap.Active))
	}
	var v FlowView
	for _, view := range snap.Active {
		if view.Address == "93.184.216.34:443" {
			v = view
			break
		}
	}
	if v.Address != "93.184.216.34:443" {
		t.Fatalf("поток не найден: %+v", snap.Active)
	}
	if v.SrcPort != 61113 {
		t.Fatalf("SrcPort = %d, хочу 61113", v.SrcPort)
	}
	if v.PID != 2557 || v.App != "Telegram" || v.BundleDir != "/Applications/Telegram.app" {
		t.Fatalf("приложение не заполнилось: %+v", v)
	}
	// бандл известен → иконка (шаг 3); токен в URL не вставляется
	if v.IconURL != "/api/icon?pid=2557" {
		t.Fatalf("IconURL = %q, хочу /api/icon?pid=2557", v.IconURL)
	}
	// поток без SrcPort остался неизвестным
	for _, view := range snap.Active {
		if view.Address == "1.2.3.4:443" && (view.PID != 0 || view.App != "" || view.IconURL != "") {
			t.Fatalf("поток без SrcPort: %+v", view)
		}
	}

	// в JSON нет srcPort/bundleDir (iconUrl есть — бандл известен)
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"srcPort", "bundleDir"} {
		if strings.Contains(string(b), key) {
			t.Fatalf("в JSON попало %q: %s", key, b)
		}
	}
	if !strings.Contains(string(b), `"iconUrl":"/api/icon?pid=2557"`) {
		t.Fatalf("iconUrl не в JSON: %s", b)
	}

	// без резолвера — PID/App нулевые, ошибок нет
	s2 := newMonitorServer(monitorModeTun, coverageAll, reg, nil, nil)
	for _, view := range s2.snapshot().Active {
		if view.Address == "93.184.216.34:443" && (view.PID != 0 || view.App != "") {
			t.Fatalf("без резолвера заполнилось: %+v", view)
		}
	}
}

func TestMonitorUIURL(t *testing.T) {
	if got := monitorUIURL(8766, "abc123"); got != "http://127.0.0.1:8766/?token=abc123" {
		t.Fatalf("monitorUIURL = %q", got)
	}
}
