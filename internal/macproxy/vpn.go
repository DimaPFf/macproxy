package macproxy

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// VPN-режим: LaunchDaemon (root) + команды vpn on/off/status (шаг 4 спеки).

func labelTun() string { return "com." + sanitizeUser() + ".macproxy.tun" }

func daemonPlistDir() string  { return "/Library/LaunchDaemons" }
func daemonPlistPath() string { return filepath.Join(daemonPlistDir(), labelTun()+".plist") }

func pacURL(cfg *Config) string {
	return fmt.Sprintf("http://127.0.0.1:%d/proxy.pac", cfg.PACPort)
}

// runSudo — команда от root с интерактивным sudo (пароль спрашивает сам sudo).
func runSudo(args ...string) error {
	c := exec.Command("sudo", args...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("sudo %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// runSudoQuiet — то же, но с захватом вывода (для ожидаемо падающих команд).
func runSudoQuiet(args ...string) (string, error) {
	c := exec.Command("sudo", args...)
	c.Stdin = os.Stdin
	out, err := c.CombinedOutput()
	return string(out), err
}

func daemonLoaded() bool {
	_, err := run("launchctl", "print", "system/"+labelTun())
	return err == nil
}

// VPNOn — установить/запустить LaunchDaemon, отключить системный PAC.
func VPNOn(cfg *Config) error {
	for _, f := range []string{"config", "proxy.pac", "tunnel-watch.sh"} {
		if _, err := os.Stat(filepath.Join(cfg.Dir, f)); err != nil {
			return fmt.Errorf("нет %s — сначала выполни `macproxy install`", filepath.Join(cfg.Dir, f))
		}
	}
	if err := copySelf(filepath.Join(cfg.Dir, "bin", "macproxy")); err != nil {
		return err
	}
	xml, err := RenderDaemonPlist(cfg)
	if err != nil {
		return err
	}
	local := filepath.Join(cfg.Dir, labelTun()+".plist")
	if err := WriteFilePerm(local, []byte(xml), 0o644); err != nil {
		return err
	}
	if err := runSudo("install", "-m", "644", "-o", "root", "-g", "wheel", local, daemonPlistPath()); err != nil {
		return err
	}
	_, _ = runSudoQuiet("launchctl", "unload", "-w", daemonPlistPath()) // идемпотентность (может быть не загружен)
	if err := runSudo("launchctl", "load", "-w", daemonPlistPath()); err != nil {
		return err
	}
	if err := disableAutoProxy(cfg.Service); err != nil {
		fmt.Printf("⚠ не отключил PAC: %v\n", err)
	}
	if len(listeners(cfg.SocksPort)) == 0 {
		fmt.Printf("⚠ SOCKS-туннель не слушает 127.0.0.1:%d — запусти `macproxy start`; демон будет ретраить\n", cfg.SocksPort)
	}
	fmt.Printf("✓ VPN включён: LaunchDaemon %s\n", labelTun())
	fmt.Printf("  проверка: macproxy vpn status (туннель и движок поднимаются до ~10 сек)\n")
	return nil
}

// VPNOff — остановить/снять LaunchDaemon, при необходимости почистить хвосты
// по state, вернуть системный PAC.
func VPNOff(cfg *Config) error {
	path := daemonPlistPath()
	if _, err := os.Stat(path); err == nil {
		if out, err := runSudoQuiet("launchctl", "unload", "-w", path); err != nil {
			fmt.Printf("⚠ launchctl unload: %v\n%s", err, out)
		}
		if err := runSudo("rm", "-f", path); err != nil {
			return err
		}
	}
	// даём демону время на штатный SIGTERM-откат (маршруты/DNS/state)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if !vpnActive(cfg.Dir) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	st, _ := loadVPNState(cfg.Dir)
	if st != nil && st.Active {
		fmt.Println("▸ демон не снял состояние — чищу по state")
		gw := st.Gateway
		if gw == "" {
			gw, _, _ = physicalDefault()
		}
		for _, r := range tunInterceptRoutes("") {
			_ = delRoute(r)
		}
		vps := vpsIP(cfg)
		if vps == "" {
			vps = cfg.SSHAddr
		}
		for _, r := range tunExceptionRoutes(vps, gw) {
			_ = delRoute(r)
		}
		for _, ip := range st.DirectHosts {
			_ = delRoute(route{dest: ip, host: true})
		}
		service := st.Service
		if service == "" {
			service = cfg.Service
		}
		if err := setSystemDNS(service, st.OrigDNS); err != nil {
			fmt.Printf("⚠ не восстановил DNS: %v\n", err)
		}
		flushDNSCache()
		st.Active = false
		_ = saveVPNState(cfg.Dir, st)
	}
	// вернуть PAC-схему
	if _, err := os.Stat(filepath.Join(cfg.Dir, "proxy.pac")); err == nil && cfg.Service != "" {
		if err := setAutoProxy(cfg.Service, pacURL(cfg)); err != nil {
			fmt.Printf("⚠ не включил PAC: %v\n", err)
		} else {
			fmt.Printf("✓ системный PAC (%s): %s\n", cfg.Service, pacURL(cfg))
		}
	}
	fmt.Println("✓ VPN выключен")
	return nil
}

// VPNStatus — состояние VPN-режима: daemon, utun, маршруты, DNS, egress.
func VPNStatus(cfg *Config) error {
	st, _ := loadVPNState(cfg.Dir)
	active := st != nil && st.Active
	plistExists := false
	if _, err := os.Stat(daemonPlistPath()); err == nil {
		plistExists = true
	}
	fmt.Println("VPN-режим:")
	fails := 0
	check := func(name string, ok bool, detail string) {
		if !ok {
			fails++
		}
		mark := "✗"
		if ok {
			mark = "✓"
		}
		fmt.Printf("  %s %-26s %s\n", mark, name, detail)
	}
	check("LaunchDaemon установлен", plistExists, daemonPlistPath())
	check("LaunchDaemon загружен", daemonLoaded(), labelTun())
	check("режим активен", active, fmt.Sprintf("state: %s", vpnStatePath(cfg.Dir)))
	if !active && !plistExists {
		fmt.Println("\nVPN-режим выключен.")
		return nil
	}
	tun := tunInterfaceWithAddr(tunLocalAddr)
	check("utun поднят", tun != "", tunLocalAddr)
	check("перехват default", tun != "" && routeInterceptedBy(tun), "0.0.0.0/1 + 128.0.0.0/1 → utun")
	check("системный DNS", systemDNSUses(cfg.Service, tunLocalAddr), fmt.Sprintf("%s → %s", cfg.Service, tunLocalAddr))
	if ip, err := directCheck(); err == nil {
		expect := ""
		if vps := vpsIP(cfg); vps != "" && active && ip != vps {
			expect = fmt.Sprintf(" (ожидался %s!)", vps)
		}
		check("egress (напрямую)", true, ip+expect)
	} else {
		check("egress (напрямую)", false, "нет ответа")
	}
	if fails > 0 {
		return fmt.Errorf("VPN-статус не чист (%d проверок)", fails)
	}
	return nil
}

func tunInterfaceWithAddr(addr string) string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, i := range ifaces {
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.String() == addr {
				return i.Name
			}
		}
	}
	return ""
}

// routeInterceptedBy — есть ли в таблице 0.0.0.0/1 через указанный utun.
func routeInterceptedBy(tun string) bool {
	out, err := run("netstat", "-rn", "-f", "inet")
	if err != nil {
		return false
	}
	return parseRouteIntercepted(out, tun)
}

func parseRouteIntercepted(out, tun string) bool {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "0/1" && f[len(f)-1] == tun {
			return true
		}
	}
	return false
}

func systemDNSUses(service, addr string) bool {
	out, err := run("scutil", "--dns")
	if err != nil {
		return false
	}
	// первый resolver-блок — основной
	inFirst := false
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "resolver #") {
			if inFirst {
				break
			}
			inFirst = true
			continue
		}
		if inFirst && strings.HasPrefix(t, "nameserver[") {
			if _, v, ok := strings.Cut(t, ":"); ok && strings.TrimSpace(v) == addr {
				return true
			}
		}
	}
	return false
}
