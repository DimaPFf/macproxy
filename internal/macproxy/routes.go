package macproxy

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
)

// route — запись таблицы маршрутизации, которой управляет macproxy.
// gw и iface взаимоисключающие: маршрут через шлюз либо через интерфейс.
type route struct {
	dest  string // IP (host) или CIDR (net)
	host  bool
	gw    string
	iface string
}

func (r route) addArgs() []string {
	kind := "-net"
	if r.host {
		kind = "-host"
	}
	args := []string{"-n", "add", kind, r.dest}
	if r.iface != "" {
		return append(args, "-interface", r.iface)
	}
	return append(args, r.gw)
}

func (r route) delArgs() []string {
	kind := "-net"
	if r.host {
		kind = "-host"
	}
	return []string{"-n", "delete", kind, r.dest}
}

// addRoute ставит маршрут. Сначала удаляет возможный хвост прошлого запуска
// (иначе "file exists" оставил бы маршрут со старым шлюзом).
func addRoute(r route) error {
	_, _ = run("route", r.delArgs()...)
	out, err := run("route", r.addArgs()...)
	if err != nil && !strings.Contains(out, "file exists") {
		return fmt.Errorf("route %v: %v\n%s", r.addArgs(), err, out)
	}
	return nil
}

func delRoute(r route) error {
	out, err := run("route", r.delArgs()...)
	if err != nil && !strings.Contains(out, "not in table") {
		return fmt.Errorf("route %v: %v\n%s", r.delArgs(), err, out)
	}
	return nil
}

// tunExceptionRoutes — что идёт мимо TUN: VPS (иначе ssh замкнётся в собственный
// туннель) и LAN. link-local (169.254/16) и multicast (224/4) исключать не нужно:
// их системные маршруты более специфичны, чем наши /1, и остаются на физическом интерфейсе.
func tunExceptionRoutes(vps, gw string) []route {
	var rs []route
	if vps != "" {
		rs = append(rs, route{dest: vps, host: true, gw: gw})
	}
	for _, lan := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		rs = append(rs, route{dest: lan, gw: gw})
	}
	return rs
}

// tunInterceptRoutes — перехват default двумя /1: родной default не удаляем,
// откат сводится к удалению этих двух записей.
func tunInterceptRoutes(tunName string) []route {
	return []route{
		{dest: "0.0.0.0/1", iface: tunName},
		{dest: "128.0.0.0/1", iface: tunName},
	}
}

// routeManager — маршруты одного TUN-сеанса: установка, мониторинг шлюза, откат.
// Потокобезопасен: host-маршруты добавляются из DNS-горутин (learnDirect),
// refresh/rollback — из цикла RunTun.
type routeManager struct {
	mu         sync.Mutex
	tunName    string
	vps        string
	gw, iface  string // текущий физический default
	exceptions []route
	intercepts []route
	directHost map[string]bool // host-маршруты /32 для direct-IP (ru)
}

// isLANIP — адреса, которые идут напрямую системными маршрутами
// (исключения LAN/VPS или loopback), host-маршруты им не нужны.
func isLANIP(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsMulticast()
}

// addDirectHost — host-маршрут /32 через текущий физический шлюз.
// IP_BOUND_IF не работает при активных /1 через utun (ENETUNREACH),
// поэтому прямой доступ к ru-IP делаем через явный маршрут.
func (m *routeManager) addDirectHost(ip string) error {
	if isLANIP(ip) {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.directHost == nil {
		m.directHost = map[string]bool{}
	}
	if m.directHost[ip] {
		return nil
	}
	if err := addRoute(route{dest: ip, host: true, gw: m.gw}); err != nil {
		return err
	}
	m.directHost[ip] = true
	return nil
}

// hasDirectHost — есть ли уже host-маршрут до ip (защита от петли в utun).
func (m *routeManager) hasDirectHost(ip string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.directHost[ip]
}

// setupRoutes ставит исключения ДО перехвата default (иначе ssh уйдёт в TUN).
// При ошибке откатывает уже поставленное.
func setupRoutes(tunName, vps string) (*routeManager, error) {
	gw, iface, err := physicalDefault()
	if err != nil {
		return nil, err
	}
	m := &routeManager{tunName: tunName, vps: vps, gw: gw, iface: iface, directHost: map[string]bool{}}
	m.exceptions = tunExceptionRoutes(vps, gw)
	m.intercepts = tunInterceptRoutes(tunName)
	for _, r := range append(append([]route{}, m.exceptions...), m.intercepts...) {
		if err := addRoute(r); err != nil {
			m.rollback()
			return nil, err
		}
	}
	return m, nil
}

// refresh — при смене сети (шлюз/интерфейс) переставляет исключения через новый шлюз.
// /1-маршруты привязаны к utun и смены сети не требуют.
func (m *routeManager) refresh() (changed bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	gw, iface, err := physicalDefault()
	if err != nil {
		return false, err
	}
	if gw == m.gw && iface == m.iface {
		return false, nil
	}
	for _, r := range m.exceptions {
		_ = delRoute(r)
	}
	for ip := range m.directHost {
		_ = delRoute(route{dest: ip, host: true})
	}
	m.gw, m.iface = gw, iface
	m.exceptions = tunExceptionRoutes(m.vps, gw)
	for _, r := range m.exceptions {
		if err := addRoute(r); err != nil {
			return false, err
		}
	}
	for ip := range m.directHost {
		if err := addRoute(route{dest: ip, host: true, gw: gw}); err != nil {
			return false, err
		}
	}
	fmt.Printf("▸ сеть сменилась: шлюз %s (%s), исключения переставлены\n", gw, iface)
	return true, nil
}

// snapshot — текущие шлюз/интерфейс и список direct-host маршрутов (для state).
func (m *routeManager) snapshot() (gw, iface string, hosts []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ip := range m.directHost {
		hosts = append(hosts, ip)
	}
	return m.gw, m.iface, hosts
}

// rollback — снимает наши маршруты: сначала перехват, потом direct-host, потом исключения.
func (m *routeManager) rollback() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.intercepts) - 1; i >= 0; i-- {
		_ = delRoute(m.intercepts[i])
	}
	for ip := range m.directHost {
		_ = delRoute(route{dest: ip, host: true})
	}
	for i := len(m.exceptions) - 1; i >= 0; i-- {
		_ = delRoute(m.exceptions[i])
	}
	m.intercepts, m.exceptions = nil, nil
	m.directHost = map[string]bool{}
}

// physicalDefault — шлюз и интерфейс физического default-маршрута.
// Именно netstat, а не route get: после перехвата /1-маршрутами `route get default`
// вернул бы utun (longest-prefix match), а строка default в таблице не меняется.
func physicalDefault() (gw, iface string, err error) {
	out, err := run("netstat", "-rn", "-f", "inet")
	if err != nil {
		return "", "", fmt.Errorf("netstat -rn: %v\n%s", err, out)
	}
	gw, iface = parseNetstatDefault(out)
	if gw == "" {
		return "", "", fmt.Errorf("нет default-маршрута (сеть отключена?)")
	}
	return gw, iface, nil
}

// parseNetstatDefault — первая строка "default" с IP-шлюзом (link# пропускаем).
// Колонки: Destination Gateway Flags Netif Expire.
func parseNetstatDefault(out string) (gw, iface string) {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "default" && net.ParseIP(f[1]) != nil {
			return f[1], f[3]
		}
	}
	return "", ""
}
