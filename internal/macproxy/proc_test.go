package macproxy

import (
	"context"
	"testing"
	"time"
)

// Фрагмент реального вывода `lsof -nP -iTCP -F pcn` (macOS): несколько
// процессов, слушатели и соединения, IPv4 и IPv6, поле f (fd) — игнорируем.
// У исходящих соединений локальный порт — левая часть "->"; у p2526 порт
// 61113 — удалённый (правая часть), в таблицу портов он не попадает.
const lsofFixture = `p2526
cmacproxy
f4
n127.0.0.1:8118
f5
n127.0.0.1:8765
f6
n127.0.0.1:8118->127.0.0.1:61113
p2557
cssh
f4
n192.168.3.7:56722->149.33.55.127:22
f6
n[::1]:1080
p3000
cGoogle Chrome Helper (Aperitif)
f11
n*:9222
p4000
ccurl
f7
n127.0.0.1:52344->93.184.216.34:443
`

func TestParseLsof(t *testing.T) {
	data := parseLsof(lsofFixture)
	wantPorts := map[int]int{
		8118:  2526, // слушатель
		8765:  2526, // слушатель
		56722: 2557, // локальный порт исходящего соединения
		1080:  2557, // IPv6-слушатель [::1]:1080
		9222:  3000, // слушатель на всех адресах (*:9222)
		52344: 4000, // локальный порт клиента (как SrcPort в Flow)
	}
	for port, wantPID := range wantPorts {
		if pid := data.ports[port]; pid != wantPID {
			t.Fatalf("ports[%d] = %d, хочу %d", port, pid, wantPID)
		}
	}
	if got := len(data.ports); got != len(wantPorts) {
		t.Fatalf("лишние порты в разборе: %v", data.ports)
	}
	if c := data.commands[2526]; c != "macproxy" {
		t.Fatalf("commands[2526] = %q, хочу %q", c, "macproxy")
	}
	if c := data.commands[3000]; c != "Google Chrome Helper (Aperitif)" {
		t.Fatalf("имя с пробелами потерялось: %q", c)
	}
	if _, ok := data.ports[22]; ok {
		t.Fatal("удалённый порт (правая часть ->) попал в таблицу")
	}
	if _, ok := data.ports[61113]; ok {
		t.Fatal("удалённый порт соединения с 127.0.0.1:8118 попал в таблицу")
	}
}

func TestParseLsofGarbage(t *testing.T) {
	// пустой вывод и мусор не должны ронять парсер
	for _, out := range []string{"", "\n", "garbage\n", "p\n", "nno-address-here\n", "pabc\ncx\nn*\n"} {
		data := parseLsof(out)
		if len(data.ports) != 0 {
			t.Fatalf("мусор %q дал порты %v", out, data.ports)
		}
	}
}

func TestParsePsComm(t *testing.T) {
	out := "    1 /sbin/launchd\n" +
		" 2274 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome\n" +
		"  910 sshd\n" + // относительное имя тоже бывает
		"\n" +
		"abc /weird\n" // не-PID — пропускаем
	exes := parsePsComm(out)
	if exes[1] != "/sbin/launchd" {
		t.Fatalf("exes[1] = %q", exes[1])
	}
	if exes[2274] != "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" {
		t.Fatalf("путь с пробелами потерялся: %q", exes[2274])
	}
	if exes[910] != "sshd" {
		t.Fatalf("exes[910] = %q", exes[910])
	}
	if _, ok := exes[0]; ok {
		t.Fatal("мусорная строка попала в разбор")
	}
}

func TestAppInfo(t *testing.T) {
	cases := []struct {
		exe, cmd   string
		wantApp    string
		wantBundle string
	}{
		// приложение из бандла
		{"/Applications/Telegram.app/Contents/MacOS/Telegram", "Telegram", "Telegram", "/Applications/Telegram.app"},
		// вложенный бандл хелпера — самый внутренний .app
		{"/Applications/Google Chrome.app/Contents/Frameworks/X.framework/Versions/1/Helpers/Google Chrome Helper (Renderer).app/Contents/MacOS/Google Chrome Helper (Renderer)",
			"Google Chrome Helper (Renderer)", "Google Chrome Helper (Renderer)",
			"/Applications/Google Chrome.app/Contents/Frameworks/X.framework/Versions/1/Helpers/Google Chrome Helper (Renderer).app"},
		// не-бандл: basename пути
		{"/usr/bin/curl", "curl", "curl", ""},
		// ps не ответил — имя команды из lsof
		{"", "macproxy", "macproxy", ""},
		// нет ни того ни другого
		{"", "", "", ""},
	}
	for _, c := range cases {
		app, bundle := appInfo(c.exe, c.cmd)
		if app != c.wantApp || bundle != c.wantBundle {
			t.Fatalf("appInfo(%q, %q) = (%q, %q), хочу (%q, %q)",
				c.exe, c.cmd, app, bundle, c.wantApp, c.wantBundle)
		}
	}
}

// newFakeResolver — резолвер на подменённых выводах внешних команд.
func newFakeResolver(lsofOut, psOut string, refreshEvery time.Duration) *ProcessResolver {
	return &ProcessResolver{
		runLsof:      func() (string, error) { return lsofOut, nil },
		runPs:        func() (string, error) { return psOut, nil },
		refreshEvery: refreshEvery,
	}
}

func TestProcessResolverLookup(t *testing.T) {
	procs := newFakeResolver(lsofFixture,
		" 2557 /usr/bin/ssh\n 3000 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome\n 4000 /usr/bin/curl\n",
		time.Hour) // долгая пауза: повторных обновлений в тесте не будет
	info := procs.Lookup(52344)
	if info.PID != 4000 || info.App != "curl" || info.BundleDir != "" {
		t.Fatalf("Lookup(52344) = %+v", info)
	}
	info = procs.Lookup(9222)
	if info.PID != 3000 || info.App != "Google Chrome" || info.BundleDir != "/Applications/Google Chrome.app" {
		t.Fatalf("Lookup(9222) = %+v", info)
	}
	// неизвестный порт (промах, обновление уже нельзя) → пустой ProcessInfo
	if info := procs.Lookup(1); info.PID != 0 {
		t.Fatalf("Lookup(1) = %+v, хочу пустой", info)
	}
	// некорректный порт — сразу пусто, без lsof
	if info := procs.Lookup(0); info.PID != 0 {
		t.Fatalf("Lookup(0) = %+v, хочу пустой", info)
	}
}

func TestProcessResolverThrottleAndRefresh(t *testing.T) {
	calls := 0
	procs := &ProcessResolver{
		runLsof: func() (string, error) {
			calls++
			return "p42\ncurl\nn127.0.0.1:5000->1.2.3.4:443\n", nil
		},
		runPs:        func() (string, error) { return "  42 /usr/bin/curl\n", nil },
		refreshEvery: time.Hour,
	}
	if info := procs.Lookup(5000); info.App != "curl" || info.PID != 42 {
		t.Fatalf("Lookup = %+v", info)
	}
	if calls != 1 {
		t.Fatalf("lsof вызван %d раз, хочу 1", calls)
	}
	// порт пропал из кэша, но пауза не прошла — повторного вызова нет
	if info := procs.Lookup(9999); info.PID != 0 || calls != 1 {
		t.Fatalf("промах раньше паузы: info=%+v calls=%d", info, calls)
	}
	// ошибка lsof — пустой результат без паники, старый кэш не затёрт
	procs.runLsof = func() (string, error) { calls++; return "", context.DeadlineExceeded }
	procs.refreshEvery = 0 // можно обновляться сразу
	if info := procs.Lookup(7777); info.PID != 0 || calls != 2 {
		t.Fatalf("ошибка lsof: info=%+v calls=%d", info, calls)
	}
	if info := procs.Lookup(5000); info.App != "curl" {
		t.Fatalf("ошибка lsof затёрла кэш: %+v", info)
	}
	// после истечения паузы данные обновляются заново
	procs.runLsof = func() (string, error) {
		calls++
		return "p43\ncnc\nn127.0.0.1:6000->1.2.3.4:443\n", nil
	}
	time.Sleep(2 * time.Millisecond)
	if info := procs.Lookup(6000); info.App != "nc" || calls != 3 {
		t.Fatalf("обновление после паузы: info=%+v calls=%d", info, calls)
	}
}
