package macproxy

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/engine"
)

// TUN-режим (спека: docs/vpn-spec.md).
// Foreground-движок utun: сплит-диалер (splitproxy.go) решает куда слать трафик —
// ru-домены/IP напрямую, остальное в SOCKS5-туннель; DNS — свой форвардер (dnsforward.go).
// Маршруты ставятся/снимаются автоматически (routes.go).
// Адреса utun — benchmark-диапазон 198.18.0.0/15, не конфликтует с реальными сетями.
const (
	tunLocalAddr = "198.18.0.1"
	tunPeerAddr  = "198.18.0.2"
	tunMTU       = 1400 // запас на накладные расходы SSH-туннеля
)

// RunTun — foreground-запуск TUN-движка (отладка, под sudo).
// Создаёт utun, терминирует TCP/UDP (gvisor); сплит по доменам через DNS-форвардер.
// Маршруты: исключения (VPS, LAN) + перехват default; мониторинг шлюза; откат по сигналу.
// Системный DNS переключается на 198.18.0.1 и восстанавливается при выходе.
func RunTun(cfg *Config) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("tun требует root: sudo macproxy tun")
	}
	if len(listeners(cfg.SocksPort)) == 0 {
		return fmt.Errorf("SOCKS-туннель не слушает 127.0.0.1:%d — сначала macproxy start", cfg.SocksPort)
	}
	vps := vpsIP(cfg)
	if vps == "" {
		return fmt.Errorf("не определил IP VPS (--ssh-addr или алиас %s в ~/.ssh/config)", cfg.SSHHost)
	}
	_, iface, err := physicalDefault()
	if err != nil {
		return fmt.Errorf("физический default: %w", err)
	}

	// системный DNS: при перезапуске после краха берём исходный из state
	// (в системе сейчас может стоять наш 198.18.0.1); иначе — текущий.
	origDNS := getSystemDNS(cfg.Service)
	if prev, err := loadVPNState(cfg.Dir); err == nil && prev != nil && prev.Active && prev.Service == cfg.Service {
		origDNS = prev.OrigDNS
	}
	resolvers := directResolverChain(scutilResolvers(), iface)
	if err := saveDNSState(cfg.Dir, origDNS); err != nil {
		return err
	}

	table := newDirectIPTable()
	fwd := newDNSForwarder(cfg, table, resolvers)
	flows := newFlowRegistry()
	sp := &splitProxy{
		socksAddr: fmt.Sprintf("127.0.0.1:%d", cfg.SocksPort),
		fwd:       fwd,
		direct:    table,
		flows:     flows,
	}
	registerSplitProxy(sp)
	// API мониторинга на 127.0.0.1:8766 (токен ~/.macproxy/ui-token):
	// ошибки запуска логируются и движок продолжает работать
	startMonitorAPI(cfg, monitorOptions{
		port:     monitorPortTun,
		mode:     monitorModeTun,
		coverage: coverageAll,
		reg:      flows,
		lookup:   fwd.LookupDomain,
	})

	before := ifaceNames()
	engine.Insert(&engine.Key{
		Device:   "utun",
		Proxy:    "macproxy://split",
		MTU:      tunMTU,
		LogLevel: "info",
	})
	engine.Start() // при ошибке завершает процесс (log.Fatalf) — для демона допустимо
	defer engine.Stop()

	name := pickNewTun(before, ifaceNames())
	if name == "" {
		return fmt.Errorf("не нашёл созданный utun-интерфейс")
	}
	if out, err := run("ifconfig", name, tunLocalAddr, tunPeerAddr, "netmask", "255.255.255.255", "up"); err != nil {
		return fmt.Errorf("ifconfig %s: %v\n%s", name, err, out)
	}
	fmt.Printf("✓ TUN-движок: %s (%s ↔ %s, MTU %d), сплит: ru напрямую, остальное → socks5://127.0.0.1:%d\n",
		name, tunLocalAddr, tunPeerAddr, tunMTU, cfg.SocksPort)

	m, err := setupRoutes(name, vps)
	if err != nil {
		return fmt.Errorf("маршруты: %w", err)
	}
	// Прямые (ru) IP и внешние прямые резолверы — host-маршруты /32 через физ. шлюз.
	sp.routeOK = m.hasDirectHost
	fwd.onDirect = func(ip string) {
		if err := m.addDirectHost(ip); err != nil {
			fmt.Printf("⚠ host-маршрут %s: %v\n", ip, err)
		}
	}
	for _, s := range resolvers {
		if err := m.addDirectHost(s); err != nil {
			fmt.Printf("⚠ host-маршрут резолвера %s: %v\n", s, err)
		}
	}
	fmt.Printf("✓ маршруты: VPS %s и LAN через %s (%s), остальное → %s\n", vps, m.gw, m.iface, name)
	fmt.Printf("✓ ru-DNS напрямую: %s\n", strings.Join(resolvers, ", "))

	dnsSrv, err := startDNSServers(fwd)
	if err != nil {
		m.rollback()
		return err
	}
	defer dnsSrv.stop()
	fmt.Printf("✓ DNS-форвардер: %s:53 (ru напрямую, остальное DNS-over-TCP через туннель)\n", tunLocalAddr)

	if err := setSystemDNS(cfg.Service, []string{tunLocalAddr}); err != nil {
		m.rollback()
		return err
	}
	flushDNSCache()
	st := &vpnState{Active: true, Service: cfg.Service, OrigDNS: origDNS}
	st.Gateway, st.Iface, st.DirectHosts = m.snapshot()
	if err := saveVPNState(cfg.Dir, st); err != nil {
		fmt.Printf("⚠ state: %v\n", err)
	}
	// порядок defer (LIFO): сначала восстановить DNS, потом снять Active.
	defer func() {
		st.Active = false
		_ = saveVPNState(cfg.Dir, st)
	}()
	defer func() {
		if err := setSystemDNS(cfg.Service, origDNS); err != nil {
			fmt.Printf("⚠ не восстановил DNS: %v\n  верни вручную: networksetup -setdnsservers %s %s\n",
				err, cfg.Service, strings.Join(origDNS, " "))
		}
		flushDNSCache()
	}()
	fmt.Printf("✓ системный DNS (%s) → %s\n", cfg.Service, tunLocalAddr)
	fmt.Println("Ctrl+C — остановить (маршруты и DNS восстанавливаются автоматически).")

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-sig:
			fmt.Println("\n▸ останавливаю TUN-движок, снимаю маршруты, восстанавливаю DNS...")
			m.rollback()
			return nil
		case <-tick.C:
			if changed, err := m.refresh(); err != nil {
				fmt.Printf("⚠ мониторинг шлюза: %v\n", err)
			} else if changed {
				fmt.Println("▸ маршруты обновлены после смены сети")
			}
			gw, ifc, hosts := m.snapshot()
			st.Gateway, st.Iface, st.DirectHosts = gw, ifc, hosts
			if err := saveVPNState(cfg.Dir, st); err != nil {
				fmt.Printf("⚠ state: %v\n", err)
			}
		}
	}
}

func ifaceNames() map[string]bool {
	m := map[string]bool{}
	ifaces, err := net.Interfaces()
	if err != nil {
		return m
	}
	for _, i := range ifaces {
		m[i.Name] = true
	}
	return m
}

// pickNewTun — новый utun-интерфейс, появившийся после старта движка.
func pickNewTun(before, after map[string]bool) string {
	for name := range after {
		if !before[name] && strings.HasPrefix(name, "utun") {
			return name
		}
	}
	return ""
}

// vpsIP — IP VPS: из конфига или резолвом ssh-алиаса (ssh -G).
func vpsIP(cfg *Config) string {
	if cfg.SSHAddr != "" {
		return cfg.SSHAddr
	}
	out, err := run("ssh", "-G", cfg.SSHHost)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, " "); ok && k == "hostname" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
