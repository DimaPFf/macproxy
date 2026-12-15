package macproxy

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"macproxy/internal/macproxy/webui"
)

// HTTP API мониторинга + CLI `macproxy flows` (спека: docs/monitor-spec.md, разд. 4.2, 5, 6).
// tun-движок — 127.0.0.1:8766 (coverage "all"), serve — 127.0.0.1:8767
// (coverage "proxy-only"); /api/health, /api/flows, /api/stream (SSE)
// и встроенная статика фронтенда — общие для обоих движков.

const (
	monitorPortTun    = 8766 // API/UI tun-движка (VPN-режим)
	monitorPortServe  = 8767 // API/UI serve (PAC-режим, HTTP-прокси)
	monitorModeTun    = "tun"
	monitorModeServe  = "http-proxy"
	coverageAll       = "all"
	coverageProxyOnly = "proxy-only"
	// sseInterval — период отправки снимка в /api/stream.
	sseInterval = time.Second
)

func uiTokenPath(dir string) string { return filepath.Join(dir, "ui-token") }

// monitorHealth — тело /api/health (без токена, без чувствительных данных).
type monitorHealth struct {
	OK       bool   `json:"ok"`
	Mode     string `json:"mode"`
	Coverage string `json:"coverage"`
}

// monitorServer — HTTP API мониторинга внутри движка. Слушает только
// 127.0.0.1; /api/flows и /api/stream требуют токен из ~/.macproxy/ui-token,
// /api/health и статика фронтенда — открыты (токен приходит в URL от `macproxy ui`).
type monitorServer struct {
	mode     string
	coverage string
	reg      *FlowRegistry
	lookup   func(ip string) string // домен по IP из DNS-кэша (nil → без доменов)
	procs    *ProcessResolver       // приложение по локальному порту (nil → без приложений)
	icons    *iconService           // PNG-иконки по PID (nil → без иконок)
	token    string                 // hex-токен; "" → защищённые эндпоинты всегда 401
}

func newMonitorServer(mode, coverage string, reg *FlowRegistry, lookup func(string) string, procs *ProcessResolver) *monitorServer {
	return &monitorServer{mode: mode, coverage: coverage, reg: reg, lookup: lookup, procs: procs}
}

func (s *monitorServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/flows", s.auth(s.handleFlows))
	mux.HandleFunc("/api/stream", s.auth(s.handleStream))
	if s.icons != nil {
		mux.HandleFunc("/api/icon", s.auth(s.icons.handleIcon))
	}
	// статика фронтенда без токена (токен страница получает в URL от `macproxy ui`);
	// /api/* перехватываются выше по совпадению, до этого роута не доходят
	mux.HandleFunc("/", s.handleUI)
	return mux
}

// auth — токен в заголовке X-Macproxy-Token или query-параметре token
// (query нужен EventSource/`<img>`). Сравнение константного времени.
func (s *monitorServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("X-Macproxy-Token")
		if tok == "" {
			tok = r.URL.Query().Get("token")
		}
		if s.token == "" || tok == "" ||
			subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (s *monitorServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, monitorHealth{OK: true, Mode: s.mode, Coverage: s.coverage})
}

func (s *monitorServer) handleFlows(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.snapshot())
}

// handleStream — SSE: сразу после подключения и далее раз в секунду —
// кадр `data: <json снимка>`. Завершаемся при отключении клиента
// (r.Context().Done()) или ошибке записи — без утечек горутин.
func (s *monitorServer) handleStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	ctx := r.Context()
	for {
		// снимок может собрать lsof (до пары секунд) — перед записью проверяем контекст
		if ctx.Err() != nil {
			return
		}
		body, err := json.Marshal(s.snapshot())
		if err != nil {
			log.Printf("monitor: снимок для /api/stream: %v", err)
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", body); err != nil {
			return // клиент отключился
		}
		fl.Flush()
		select {
		case <-ctx.Done():
			return
		case <-time.After(sseInterval):
		}
	}
}

// handleUI — статика встроенного фронтенда. Неизвестные пути отдаём как
// index.html (SPA-fallback), кроме /api/* — они остаются ошибкой 404.
func (s *monitorServer) handleUI(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		http.NotFound(w, r)
		return
	}
	webui.Handler().ServeHTTP(w, r)
}

// snapshot — снимок с доменами (по IP адресов назначения) и приложениями
// (по локальным портам клиентов). Резолвер вызывается здесь, а не в hot path,
// и сам прореживает вызовы lsof внутренним кэшем.
func (s *monitorServer) snapshot() Snapshot {
	snap := s.reg.Snapshot()
	snap.Mode, snap.Coverage = s.mode, s.coverage
	fillDomains(snap.Active, s.lookup)
	fillDomains(snap.Recent, s.lookup)
	fillProcesses(snap.Active, s.procs)
	fillProcesses(snap.Recent, s.procs)
	fillIconURLs(snap.Active)
	fillIconURLs(snap.Recent)
	return snap
}

func fillDomains(views []FlowView, lookup func(string) string) {
	if lookup == nil {
		return
	}
	for i := range views {
		if views[i].Domain != "" {
			continue
		}
		host, _, err := net.SplitHostPort(views[i].Address)
		if err != nil {
			continue // адрес не "ip:port" — домена нет
		}
		views[i].Domain = lookup(host)
	}
}

// fillProcesses — PID/приложение по локальному порту клиента. Заполняем
// только неизвестные (PID == 0): обычно это все потоки TUN-движка —
// процесс определяется при снимке, а не при регистрации соединения.
func fillProcesses(views []FlowView, procs *ProcessResolver) {
	if procs == nil {
		return
	}
	for i := range views {
		if views[i].PID != 0 || views[i].SrcPort == 0 {
			continue
		}
		info := procs.Lookup(views[i].SrcPort)
		if info.PID == 0 {
			continue // не нашли — остаётся «Неизвестно»
		}
		views[i].PID, views[i].App, views[i].BundleDir = info.PID, info.App, info.BundleDir
	}
}

// fillIconURLs — ссылка на иконку там, где известен бандл (разд. 4.5).
// Токен в URL не вставляем — его подставит фронт (query).
func fillIconURLs(views []FlowView) {
	for i := range views {
		if views[i].PID != 0 && views[i].BundleDir != "" {
			views[i].IconURL = fmt.Sprintf("/api/icon?pid=%d", views[i].PID)
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// monitorOptions — параметры API мониторинга конкретного движка:
// tun слушает 8766 (mode "tun", coverage "all"), serve — 8767
// (mode "http-proxy", coverage "proxy-only").
type monitorOptions struct {
	port     int                 // 127.0.0.1:<port>
	mode     string              // "tun" | "http-proxy"
	coverage string              // "all" | "proxy-only"
	reg      *FlowRegistry       // реестр потоков движка
	lookup   func(string) string // домен по IP из DNS-кэша; nil — домены уже в Domain (serve)
}

// startMonitorAPI — запускает API в горутине. Ошибка (занятый порт, токен)
// логируется и движок продолжает работать: мониторинг не роняет трафик.
func startMonitorAPI(cfg *Config, o monitorOptions) {
	token, err := ensureUIToken(cfg.Dir)
	if err != nil {
		// без файла токена /api/flows не авторизуется — health останется доступен
		log.Printf("monitor: токен: %v (доступен только /api/health)", err)
	}
	procs := NewProcessResolver()
	s := newMonitorServer(o.mode, o.coverage, o.reg, o.lookup, procs)
	s.token = token
	s.icons = newIconService(cfg.Dir, procs)
	addr := fmt.Sprintf("127.0.0.1:%d", o.port)
	srv := &http.Server{Addr: addr, Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("monitor: API на %s не запущен: %v", addr, err)
		}
	}()
	log.Printf("monitor: API %s (%s/%s; health без токена, flows с X-Macproxy-Token)", addr, o.mode, o.coverage)
}

// ensureUIToken — токен API: 32 случайных байта hex в cfg.Dir/ui-token, 0600.
// Нет файла — создать; процесс root — отдать файл владельцу cfg.Dir.
func ensureUIToken(dir string) (string, error) {
	path := uiTokenPath(dir)
	tok := ""
	if b, err := os.ReadFile(path); err == nil {
		tok = strings.TrimSpace(string(b))
	}
	if tok == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("генерация токена: %w", err)
		}
		tok = hex.EncodeToString(buf)
		if err := WriteFilePerm(path, []byte(tok+"\n"), 0o600); err != nil {
			return "", err
		}
	}
	if os.Geteuid() == 0 {
		// root-демон записал файл в домашний каталог пользователя — вернуть владение
		if st, err := os.Stat(dir); err == nil {
			if u, ok := st.Sys().(*syscall.Stat_t); ok {
				_ = os.Chown(path, int(u.Uid), int(u.Gid)) // ошибка не критична
			}
		}
	}
	return tok, nil
}

// readUIToken — чтение токена для CLI-команд.
func readUIToken(dir string) (string, error) {
	b, err := os.ReadFile(uiTokenPath(dir))
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", errors.New("файл токена пуст")
	}
	return tok, nil
}

// ---- CLI: macproxy flows ----

var monitorHTTPClient = &http.Client{Timeout: 2 * time.Second}

// monitorPorts — порты движков для выбора активного (порядок задаёт
// приоритет: tun → serve). Вынесено в переменную для тестов.
var monitorPorts = []int{monitorPortTun, monitorPortServe}

// findMonitorEngine — активный движок: проверяем /api/health на 8766 (tun),
// затем на 8767 (serve).
func findMonitorEngine() (int, error) {
	for _, port := range monitorPorts {
		if h, err := monitorHealthCheck(port); err == nil && h.OK {
			return port, nil
		}
	}
	return 0, errors.New("движок не запущен: выполните `macproxy vpn on` или `macproxy restart` (PAC-режим без VPN: `macproxy serve`)")
}

func monitorHealthCheck(port int) (*monitorHealth, error) {
	resp, err := monitorHTTPClient.Get(fmt.Sprintf("http://127.0.0.1:%d/api/health", port))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var h monitorHealth
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return nil, err
	}
	return &h, nil
}

// Flows — команда `macproxy flows`: текстовая таблица потоков активного движка.
func Flows(cfg *Config) error {
	port, err := findMonitorEngine()
	if err != nil {
		return err
	}
	token, err := readUIToken(cfg.Dir)
	if err != nil {
		return fmt.Errorf("нет токена API (%s): перезапусти движок, чтобы он создал файл", uiTokenPath(cfg.Dir))
	}
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/flows", port), nil)
	req.Header.Set("X-Macproxy-Token", token)
	resp, err := monitorHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("движок на %d не отвечает: %w", port, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		// ok
	case http.StatusUnauthorized:
		return fmt.Errorf("движок не принял токен: удали %s и перезапусти движок", uiTokenPath(cfg.Dir))
	default:
		return fmt.Errorf("движок ответил HTTP %d", resp.StatusCode)
	}
	var snap Snapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		return fmt.Errorf("разбор снимка: %w", err)
	}
	printFlowsTable(snap)
	return nil
}

// ---- CLI: macproxy ui ----

// monitorUIURL — адрес веб-мониторинга с токеном в query (нужен EventSource).
func monitorUIURL(port int, token string) string {
	return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token)
}

// UI — команда `macproxy ui`: находит активный движок и открывает
// веб-мониторинг в браузере (`open`); с noOpen — только печатает URL.
func UI(cfg *Config, noOpen bool) error {
	port, err := findMonitorEngine()
	if err != nil {
		return err
	}
	token, err := readUIToken(cfg.Dir)
	if err != nil {
		return fmt.Errorf("нет токена API (%s): перезапусти движок, чтобы он создал файл", uiTokenPath(cfg.Dir))
	}
	url := monitorUIURL(port, token)
	if !noOpen {
		if out, err := run("open", url); err != nil {
			fmt.Printf("⚠ не открыл браузер: %v %s\n", err, strings.TrimSpace(out))
		}
	}
	fmt.Println(url)
	return nil
}

// printFlowsTable — таблица активных + «Недавно закрытые» (последние несколько).
func printFlowsTable(snap Snapshot) {
	now := time.Now()
	writeTable := func(views []FlowView, closed bool) {
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "APP\tDOMAIN\tADDRESS\tROUTE\t↑\t↓\tDURATION")
		for _, f := range views {
			end := now
			if closed && f.ClosedAt != nil {
				end = *f.ClosedAt
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				orDash(f.App), orDash(f.Domain), f.Address,
				strings.ToUpper(string(f.Route)),
				formatBytesRu(f.BytesUp), formatBytesRu(f.BytesDown),
				formatDurationTable(end.Sub(f.StartedAt)))
		}
		_ = w.Flush()
	}
	writeTable(snap.Active, false)
	// недавние закрытые: до 10 последних (в снимке идут от старых к свежим)
	const maxRecentShown = 10
	from := len(snap.Recent) - maxRecentShown
	if from < 0 {
		from = 0
	}
	if n := len(snap.Recent) - from; n > 0 {
		fmt.Println("\nНедавно закрытые:")
		recent := make([]FlowView, 0, n)
		for i := len(snap.Recent) - 1; i >= from; i-- {
			recent = append(recent, snap.Recent[i]) // свежие сверху
		}
		writeTable(recent, true)
	}
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// formatBytesRu — байты по 1024 с запятой-десятичным разделителем:
// "0 Б", "512 Б", "1,5 КБ", "12,4 МБ", "3,5 ГБ" (свыше — ГБ, единицы в спеке).
func formatBytesRu(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d Б", n)
	}
	units := []string{"КБ", "МБ", "ГБ"}
	v := float64(n)
	i := -1
	for v >= unit && i < len(units)-1 {
		v /= unit
		i++
	}
	s := strconv.FormatFloat(v, 'f', 1, 64)
	s = strings.Replace(s, ".", ",", 1)
	if strings.HasSuffix(s, ",0") { // как Intl ru-RU: без хвостовых нулей
		s = s[:len(s)-2]
	}
	return s + " " + units[i]
}

// formatDurationTable — длительность HH:MM:SS (часы не обрезаем).
func formatDurationTable(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Truncate(time.Second)
	h := int(d / time.Hour)
	m := int((d % time.Hour) / time.Minute)
	s := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}
