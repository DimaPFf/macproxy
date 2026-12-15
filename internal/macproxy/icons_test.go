package macproxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeBundle — бандл .app во временном каталоге: Info.plist (может быть
// пустым) и список icns-файлов в Resources (в том числе в подкаталоге).
func fakeBundle(t *testing.T, dir, name, plistJSON string, icnsFiles ...string) string {
	t.Helper()
	bundle := filepath.Join(dir, name+".app")
	res := filepath.Join(bundle, "Contents", "Resources")
	if err := os.MkdirAll(res, 0o755); err != nil {
		t.Fatal(err)
	}
	if plistJSON != "" {
		if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), []byte(plistJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range icnsFiles {
		if f == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(res, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(res, f), []byte("icns-bytes "+f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return bundle
}

// newTestIconService — иконки на подменённых внешних командах.
func newTestIconService(dir string, procs *ProcessResolver) *iconService {
	return &iconService{
		dir:    dir,
		procs:  procs,
		plutil: plutilJSON, // переопределяется тестом
		sips:   sipsConvertPNG,
		qlman:  qlmanagePNG,
	}
}

func TestBundleIconFileFromJSON(t *testing.T) {
	cases := []struct {
		name string
		data string
		want string
	}{
		{"с расширением", `{"CFBundleIconFile":"app.icns"}`, "app.icns"},
		{"без расширения — добавляем .icns", `{"CFBundleIconFile":"AppIcon"}`, "AppIcon.icns"},
		{"пустое поле", `{"CFBundleIconFile":""}`, ""},
		{"поле нет", `{"CFBundleName":"X"}`, ""},
		{"не JSON", "garbage", ""},
	}
	for _, c := range cases {
		if got := bundleIconFileFromJSON([]byte(c.data)); got != c.want {
			t.Fatalf("%s: bundleIconFileFromJSON = %q, хочу %q", c.name, got, c.want)
		}
	}
}

func TestFirstGlobICNS(t *testing.T) {
	dir := t.TempDir()

	// без icns — пусто
	b := fakeBundle(t, dir, "Empty", "", "")
	if got := firstGlobICNS(b); got != "" {
		t.Fatalf("firstGlobICNS = %q, хочу пусто", got)
	}

	// единственный icns в Resources
	b = fakeBundle(t, dir, "One", "", "zeta.icns")
	if got := firstGlobICNS(b); got != filepath.Join(b, "Contents", "Resources", "zeta.icns") {
		t.Fatalf("firstGlobICNS = %q", got)
	}

	// несколько — первый алфавитно; вложенный подкаталог тоже находится
	b = fakeBundle(t, dir, "Many", "", "beta.icns", "sub/alpha.icns", "alpha.icns")
	want := filepath.Join(b, "Contents", "Resources", "alpha.icns")
	if got := firstGlobICNS(b); got != want {
		t.Fatalf("firstGlobICNS = %q, хочу %q", got, want)
	}
}

func TestProcessResolverLookupPID(t *testing.T) {
	lsofOut := "p77\ncapp\nn127.0.0.1:7000->1.2.3.4:443\n"
	procs := newFakeResolver(lsofOut, "  77 /Applications/Whatever.app/Contents/MacOS/Whatever\n", time.Hour)

	if info := procs.LookupPID(0); info.PID != 0 {
		t.Fatalf("LookupPID(0) = %+v, хочу пустой", info)
	}
	info := procs.LookupPID(77)
	if info.PID != 77 || info.BundleDir != "/Applications/Whatever.app" {
		t.Fatalf("LookupPID(77) = %+v", info)
	}
	// неизвестный PID, пауза не прошла — без второго lsof
	if info := procs.LookupPID(999); info.PID != 0 {
		t.Fatalf("LookupPID(999) = %+v, хочу пустой", info)
	}
	// после паузы разрешено одно обновление
	time.Sleep(2 * time.Millisecond)
	procs.refreshEvery = 0
	if info := procs.LookupPID(999); info.PID != 0 {
		t.Fatalf("LookupPID(999) после обновления = %+v", info)
	}
}

// TestIconPIDAnd404 — валидация pid и 404 на неудачах; каждый неудачный
// запрос не штурмует lsof повторно (прореживание резолвера).
func TestIconPIDAnd404(t *testing.T) {
	dir := t.TempDir()
	lsofCalls := 0
	procs := &ProcessResolver{
		runLsof:      func() (string, error) { lsofCalls++; return "", nil },
		runPs:        func() (string, error) { return "", nil },
		refreshEvery: time.Hour,
	}
	icons := newTestIconService(dir, procs)

	srv := newMonitorServer(monitorModeTun, coverageAll, newFlowRegistry(), nil, nil)
	srv.token = "tok"
	srv.icons = icons
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	get := func(path string) *http.Response {
		t.Helper()
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		resp, err := http.Get(ts.URL + path + sep + "token=tok")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp
	}

	for _, path := range []string{"/api/icon?pid=abc", "/api/icon?pid=-5", "/api/icon", "/api/icon?pid="} {
		if resp := get(path); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: HTTP %d, хочу 400", path, resp.StatusCode)
		}
	}
	if lsofCalls != 0 {
		t.Fatalf("невалидный pid вызвал lsof %d раз, хочу 0", lsofCalls)
	}

	// pid не в кэше → одно обновление снимка, всё ещё 404
	if resp := get("/api/icon?pid=555"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("неизвестный pid: HTTP %d, хочу 404", resp.StatusCode)
	}
	// повторный запрос раньше паузы — lsof больше не вызывался
	if resp := get("/api/icon?pid=555"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("повтор: HTTP %d, хочу 404", resp.StatusCode)
	}
	if lsofCalls != 1 {
		t.Fatalf("lsof вызван %d раз, хочу 1 (иконочный эндпоинт не должен штурмовать lsof)", lsofCalls)
	}

	// бандл известен, но каталога на диске нет → 404
	bundle := filepath.Join(dir, "Ghost.app") // не создаём
	procs.runLsof = func() (string, error) {
		return "p88\ncghost\nn127.0.0.1:8000->1.2.3.4:443\n", nil
	}
	procs.runPs = func() (string, error) {
		return "  88 " + filepath.Join(bundle, "Contents", "MacOS", "ghost") + "\n", nil
	}
	procs.refreshEvery = 0 // разрешаем обновление сразу
	if resp := get("/api/icon?pid=88"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("несуществующий бандл: HTTP %d, хочу 404", resp.StatusCode)
	}
}

// TestIconAuthAndSuccess — авторизация как у /api/flows; успешная сборка:
// plutil → CFBundleIconFile → sips → PNG; заголовки и файл кэша.
func TestIconAuthAndSuccess(t *testing.T) {
	dir := t.TempDir()
	bundle := fakeBundle(t, dir, "TestApp", `{"CFBundleIconFile":"AppIcon"}`, "AppIcon.icns")
	procs := newFakeResolver(
		"p42\ntestapp\nn127.0.0.1:9000->1.2.3.4:443\n",
		"  42 "+filepath.Join(bundle, "Contents", "MacOS", "testapp")+"\n",
		time.Hour,
	)

	icons := newTestIconService(dir, procs)
	converts := 0
	icons.sips = func(icns, out string) error {
		converts++
		if icns != filepath.Join(bundle, "Contents", "Resources", "AppIcon.icns") {
			t.Errorf("sips получил %q", icns)
		}
		return os.WriteFile(out, []byte("PNG-DATA"), 0o644)
	}

	srv := newMonitorServer(monitorModeTun, coverageAll, newFlowRegistry(), nil, nil)
	srv.token = "tok"
	srv.icons = icons
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	// без токена — 401
	resp, err := http.Get(ts.URL + "/api/icon?pid=42")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без токена: HTTP %d, хочу 401", resp.StatusCode)
	}

	do := func(path string, header bool) (*http.Response, []byte) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if header {
			req.Header.Set("X-Macproxy-Token", "tok")
		} else {
			req.URL.RawQuery += "&token=tok"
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

	// токен в query (как <img> на фронте)
	resp, body := do("/api/icon?pid=42", false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d, хочу 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if string(body) != "PNG-DATA" {
		t.Fatalf("тело ответа = %q", body)
	}

	// кэш записан на диск
	matches, _ := filepath.Glob(filepath.Join(dir, "icons", "*.png"))
	if len(matches) != 1 {
		t.Fatalf("в кэше %d файлов: %v", len(matches), matches)
	}
	if st, err := os.Stat(matches[0]); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("права кэша = %v, ошибка %v", st, err)
	}

	// токен в заголовке
	if resp, body = do("/api/icon?pid=42", true); resp.StatusCode != http.StatusOK {
		t.Fatalf("токен в заголовке: HTTP %d", resp.StatusCode)
	}
	if string(body) != "PNG-DATA" {
		t.Fatalf("кэш не отработал: %q", body)
	}

	// попадание в кэш: конвертер больше не вызывался
	if converts != 1 {
		t.Fatalf("sips вызван %d раз, хочу 1 (второй запрос должен идти из кэша)", converts)
	}
}

// TestIconFallbacks — plutil не сработал → первый *.icns из Resources;
// sips не смог → qlmanage; оба не смогли → 404.
func TestIconFallbacks(t *testing.T) {
	dir := t.TempDir()
	bundle := fakeBundle(t, dir, "FallbackApp", `{"CFBundleIconFile":"nope"}`, "Other.icns")
	procs := newFakeResolver(
		"p99\nfb\nn127.0.0.1:9100->1.2.3.4:443\n",
		"  99 "+filepath.Join(bundle, "Contents", "MacOS", "fb")+"\n",
		time.Hour,
	)

	icons := newTestIconService(dir, procs)
	icons.plutil = func(string) ([]byte, error) { return nil, context.DeadlineExceeded }
	icons.sips = func(string, string) error { return context.DeadlineExceeded }
	icons.qlman = func(b, outDir string) (string, error) {
		if b != bundle {
			t.Errorf("qlmanage получил %q", b)
		}
		p := filepath.Join(outDir, "FallbackApp.png")
		return p, os.WriteFile(p, []byte("QL-PNG"), 0o644)
	}

	srv := newMonitorServer(monitorModeTun, coverageAll, newFlowRegistry(), nil, nil)
	srv.token = "tok"
	srv.icons = icons
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/icon?pid=99&token=tok")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "QL-PNG" {
		t.Fatalf("fallback: HTTP %d body=%q, хочу 200 QL-PNG", resp.StatusCode, body)
	}

	// оба конвертера не смогли → 404 (отдельный сервер: mux уже собран с icons)
	icons2 := newTestIconService(filepath.Join(dir, "cache2"), procs)
	icons2.plutil = icons.plutil
	icons2.sips = icons.sips
	icons2.qlman = func(string, string) (string, error) { return "", context.DeadlineExceeded }
	srv2 := newMonitorServer(monitorModeTun, coverageAll, newFlowRegistry(), nil, nil)
	srv2.token = "tok"
	srv2.icons = icons2
	ts2 := httptest.NewServer(srv2.handler())
	defer ts2.Close()
	resp2, err := http.Get(ts2.URL + "/api/icon?pid=99&token=tok")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("оба конвертера упали: HTTP %d, хочу 404", resp2.StatusCode)
	}
}

// TestIconSnapshotHasIconURL — в /api/flows потоки с известным бандлом
// получают iconUrl (без токена), остальные — без него (omitempty).
func TestIconSnapshotHasIconURL(t *testing.T) {
	reg := newFlowRegistry()
	reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteTunnel, SrcPort: 61113})
	procs := newFakeResolver(
		"p2557\ntg\nn192.168.3.7:61113->149.33.55.127:22\n",
		" 2557 /Applications/Telegram.app/Contents/MacOS/Telegram\n",
		time.Hour,
	)
	s := newMonitorServer(monitorModeTun, coverageAll, reg, nil, procs)
	b, err := json.Marshal(s.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"iconUrl":"/api/icon?pid=2557"`) {
		t.Fatalf("iconUrl не появился: %s", b)
	}
	// токен в iconUrl не вставляется
	if strings.Contains(string(b), "token") {
		t.Fatalf("в iconUrl попал токен: %s", b)
	}
}
