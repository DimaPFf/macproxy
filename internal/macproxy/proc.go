package macproxy

import (
	"context"
	"log"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Определение приложения по локальному порту клиента (спека: docs/monitor-spec.md, разд. 4.4).
// Без cgo: снимок сокетов берём у lsof (-F pcn), пути исполняемых файлов — у ps.
// Обновление ленивое и прореженное: вызов происходит только при промахе по кэшу,
// не чаще раза в procRefreshEvery. Ошибки внешних команд не роняют движок —
// приложение остаётся неизвестным.

const (
	// procRefreshEvery — минимальная пауза между обновлениями снимка при промахе
	// (спека: снимок не чаще раза в ~1–2 c, лениво по требованию).
	procRefreshEvery = time.Second
	// procCmdTimeout — таймаут на вызов внешней команды (lsof/ps).
	procCmdTimeout = 2 * time.Second
)

// ProcessInfo — что известно о процессе-владельце порта.
type ProcessInfo struct {
	PID       int
	App       string // "Telegram", "curl"; "" если неизвестно
	BundleDir string // путь до .app, если приложение из бандла
}

// ProcessResolver — кэш «локальный порт → процесс» с ленивым обновлением.
type ProcessResolver struct {
	// внешние команды — подменяются в тестах
	runLsof func() (string, error)
	runPs   func() (string, error)

	refreshEvery time.Duration // пауза между обновлениями снимка

	mu    sync.Mutex
	cache map[int]ProcessInfo
	byPID map[int]ProcessInfo // индекс PID → ProcessInfo (для /api/icon, шаг 3)
	last  time.Time           // время последнего (запущенного) обновления снимка
}

func NewProcessResolver() *ProcessResolver {
	return &ProcessResolver{
		runLsof:      lsofTCPSnapshot,
		runPs:        psCommSnapshot,
		refreshEvery: procRefreshEvery,
	}
}

// LookupPID — процесс по PID из кэша (нужно иконкам, разд. 4.5). При промахе
// разрешено одно обновление снимка — с той же прореживающей паузой, что и у
// Lookup: на каждый иконочный запрос lsof не запускается.
func (p *ProcessResolver) LookupPID(pid int) ProcessInfo {
	if pid <= 0 {
		return ProcessInfo{}
	}
	p.mu.Lock()
	if info, ok := p.byPID[pid]; ok {
		p.mu.Unlock()
		return info
	}
	if time.Since(p.last) < p.refreshEvery {
		p.mu.Unlock()
		return ProcessInfo{}
	}
	p.last = time.Now()
	p.mu.Unlock()

	p.refresh()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byPID[pid] // не нашли — пустой ProcessInfo
}

// Lookup — процесс, слушающий/держащий локальный порт. Пустой ProcessInfo
// (PID 0) — порт не найден (ещё не обновились, UDP или короткоживущее
// соединение). Блокируется не дольше одного вызова lsof/ps (≤ procCmdTimeout).
func (p *ProcessResolver) Lookup(localPort int) ProcessInfo {
	if localPort <= 0 {
		return ProcessInfo{}
	}
	p.mu.Lock()
	if info, ok := p.cache[localPort]; ok {
		p.mu.Unlock()
		return info
	}
	if time.Since(p.last) < p.refreshEvery {
		p.mu.Unlock()
		return ProcessInfo{}
	}
	// занимаем слот до запуска команд: параллельные Lookup не штурмуют lsof
	p.last = time.Now()
	p.mu.Unlock()

	p.refresh()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cache[localPort] // не нашли — пустой ProcessInfo
}

// refresh — один проход: lsof (порты и PID) + ps (пути исполняемых файлов).
// При ошибке lsof старый кэш сохраняем: частичные данные лучше нуля.
func (p *ProcessResolver) refresh() {
	out, err := p.runLsof()
	if err != nil {
		log.Printf("proc: lsof: %v", err)
		return
	}
	data := parseLsof(out)

	// пути исполняемых файлов: ps мог не сработать — обойдёмся именами из lsof
	exes := map[int]string{}
	if psOut, err := p.runPs(); err == nil {
		exes = parsePsComm(psOut)
	} else {
		log.Printf("proc: ps: %v", err)
	}

	cache := make(map[int]ProcessInfo, len(data.ports))
	byPID := make(map[int]ProcessInfo, len(cache))
	for port, pid := range data.ports {
		app, bundle := appInfo(exes[pid], data.commands[pid])
		info := ProcessInfo{PID: pid, App: app, BundleDir: bundle}
		cache[port] = info
		byPID[pid] = info
	}
	p.mu.Lock()
	p.cache = cache
	p.byPID = byPID
	p.mu.Unlock()
}

// lsofSnapshot — разобранный вывод `lsof -nP -iTCP -F pcn`.
type lsofSnapshot struct {
	ports    map[int]int    // локальный порт → PID
	commands map[int]string // PID → имя команды (поле c)
}

// parseLsof — чистая функция разбора вывода lsof в формате -F: строки
// «p<PID>», «c<имя>», «n<адрес>» (прочие поля — f, T и т.п. — пропускаем).
// Адрес бывает вида "127.0.0.1:8118->1.2.3.4:443" (соединение), "*:8765"
// (слушатель) или "[::1]:1080" (IPv6) — берём порт локальной части.
func parseLsof(out string) lsofSnapshot {
	snap := lsofSnapshot{ports: map[int]int{}, commands: map[int]string{}}
	pid := 0
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 2 {
			continue
		}
		field, value := line[:1], line[1:]
		switch field {
		case "p":
			if v, err := strconv.Atoi(value); err == nil && v > 0 {
				pid = v
			} else {
				pid = 0
			}
		case "c":
			if pid != 0 {
				snap.commands[pid] = value
			}
		case "n":
			if port, ok := lsofLocalPort(value); ok && pid != 0 {
				snap.ports[port] = pid
			}
		}
	}
	return snap
}

// lsofLocalPort — локальный порт из поля n; ok=false, если распознать не удалось.
func lsofLocalPort(n string) (int, bool) {
	local := n
	if i := strings.Index(n, "->"); i >= 0 {
		local = n[:i] // у соединения локальная часть — слева
	}
	i := strings.LastIndexByte(local, ':')
	if i < 0 {
		return 0, false
	}
	port, err := strconv.Atoi(local[i+1:])
	if err != nil || port <= 0 || port > 65535 {
		return 0, false
	}
	return port, true
}

// parsePsComm — вывод `ps -axo pid=,comm=`: PID → путь исполняемого файла.
func parsePsComm(out string) map[int]string {
	exes := map[int]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		pidStr, comm, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(pidStr)
		if err != nil {
			continue
		}
		exes[pid] = strings.TrimSpace(comm)
	}
	return exes
}

// appInfo — имя приложения и каталог бандла. Если исполняемый файл лежит
// внутри X.app/Contents/... — берём самый внутренний бандл (у хелперов
// Chrome это их вложенный .app); иначе basename пути; если пути нет
// (ps не ответил) — имя команды из lsof.
func appInfo(exe, cmd string) (app, bundleDir string) {
	if i := strings.LastIndex(exe, ".app/"); i >= 0 {
		bundle := exe[:i+len(".app")]
		if name := strings.TrimSuffix(filepath.Base(bundle), ".app"); name != "" {
			return name, bundle
		}
	}
	if exe != "" {
		return filepath.Base(exe), ""
	}
	return cmd, ""
}

// lsofTCPSnapshot — фактический вызов lsof (только TCP, без имён хостов/портов).
func lsofTCPSnapshot() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), procCmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP", "-F", "pcn").Output()
	return string(out), err
}

// psCommSnapshot — пути исполняемых файлов всех процессов одним вызовом.
func psCommSnapshot() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), procCmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,comm=").Output()
	return string(out), err
}
