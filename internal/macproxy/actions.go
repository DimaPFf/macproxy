package macproxy

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Install — полная установка на этот Mac.
func Install(cfg *Config, genKey, yes, noEnv bool) error {
	if cfg.SSHHost == "" {
		return fmt.Errorf("укажи --ssh-host (алиас в ~/.ssh/config)")
	}
	// 1. конфиг
	if err := SaveConfig(cfg); err != nil {
		return err
	}
	for _, d := range []string{cfg.Dir, filepath.Join(cfg.Dir, "logs"), filepath.Join(cfg.Dir, "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	fmt.Printf("▸ конфиг: %s\n", configPath(cfg.Dir))

	// 2. ssh-config bootstrap
	changed, err := UpsertSSHConfig(cfg)
	if err != nil {
		return err
	}
	if changed {
		fmt.Printf("▸ ~/.ssh/config: добавлен/обновлён Host %s → %s\n", cfg.SSHHost, cfg.SSHAddr)
	}

	// 3. ключ
	pub, created, err := EnsureKey(genKey || yes)
	if err != nil {
		return err
	}
	if pub == "" {
		if !genKey && !yes && !confirm("SSH-ключа нет — сгенерировать "+KeyPath()+"?") {
			return fmt.Errorf("нужен ssh-ключ: сделай ssh-keygen сам или повтори install с --gen-key")
		}
		pub, created, err = EnsureKey(true)
		if err != nil {
			return err
		}
	}
	if created {
		fmt.Printf("▸ сгенерирован ключ %s\n", KeyPath())
	}

	// 4. pre-flight
	fmt.Print("▸ проверяю доступ к VPS... ")
	if err := SSHPreflight(cfg); err != nil {
		fmt.Println("✗")
		fmt.Printf("\nSSH-доступ не работает. Сделай это и повтори install:\n")
		fmt.Printf("  1) добавь публичный ключ в authorized_keys на VPS:\n     %s\n", strings.TrimSpace(pub))
		fmt.Printf("  2) проверь руками: ssh %s\n", cfg.SSHHost)
		return err
	}
	fmt.Println("✓")

	// 5. рендер файлов
	pac, err := RenderPAC(cfg)
	if err != nil {
		return err
	}
	if err := WriteFilePerm(filepath.Join(cfg.Dir, "proxy.pac"), []byte(pac), 0o644); err != nil {
		return err
	}
	watch, err := RenderWatch(cfg)
	if err != nil {
		return err
	}
	if err := WriteFilePerm(filepath.Join(cfg.Dir, "tunnel-watch.sh"), []byte(watch), 0o755); err != nil {
		return err
	}
	if err := copySelf(filepath.Join(cfg.Dir, "bin", "macproxy")); err != nil {
		return err
	}
	fmt.Printf("▸ файлы: %s/{proxy.pac,tunnel-watch.sh,bin/macproxy}\n", cfg.Dir)

	// 6. LaunchAgents
	bin := filepath.Join(cfg.Dir, "bin", "macproxy")
	watchPlist := plistXML(labelWatch(),
		[]string{"/bin/zsh", filepath.Join(cfg.Dir, "tunnel-watch.sh")},
		filepath.Join(cfg.Dir, "logs", "watch-stdout.log"),
		filepath.Join(cfg.Dir, "logs", "watch-stderr.log"))
	servePlist := plistXML(labelServe(),
		[]string{bin, "serve"},
		filepath.Join(cfg.Dir, "logs", "serve.log"),
		filepath.Join(cfg.Dir, "logs", "serve.log"))
	for path, xml := range map[string]string{
		plistWatchPath(cfg): watchPlist,
		plistServePath(cfg): servePlist,
	} {
		if err := WriteFilePerm(path, []byte(xml), 0o644); err != nil {
			return err
		}
		if err := launchctlLoad(path); err != nil {
			return err
		}
		fmt.Printf("▸ LaunchAgent: %s\n", filepath.Base(path))
	}

	// 7. системный PAC (в активном VPN-режиме не включаем — PAC выключен до vpn off)
	if vpnActive(cfg.Dir) {
		fmt.Printf("▸ VPN-режим активен — системный PAC не включаю (вернёт vpn off)\n")
	} else if err := setAutoProxy(cfg.Service, pacURL(cfg)); err != nil {
		return err
	} else {
		fmt.Printf("▸ системный PAC (%s): %s\n", cfg.Service, pacURL(cfg))
	}

	// 8. env для шелла
	if !noEnv {
		installShellEnv(cfg, yes)
	}

	// 9. статус
	fmt.Println()
	return Status(cfg)
}

func installShellEnv(cfg *Config, yes bool) {
	rc := ShellRCPath()
	if rc == "" {
		fmt.Println("⚠ нестандартный шелл — добавь руками в свой rc-файл:")
		fmt.Print(indent(EnvBlock(cfg), "  "))
		return
	}
	if HasBlock(rc, rcBegin) {
		if err := UpsertBlock(rc, rcBegin, rcEnd, EnvBlock(cfg), 0o644); err != nil {
			fmt.Printf("⚠ не смог обновить %s: %v\n", rc, err)
			return
		}
		fmt.Printf("▸ env-блок обновлён: %s\n", rc)
		return
	}
	if !yes {
		fmt.Printf("Дописать прокси-env в конец %s? [y/N] ", rc)
		r := bufio.NewReader(os.Stdin)
		line, _ := r.ReadString('\n')
		line = strings.ToLower(strings.TrimSpace(line))
		if line != "y" && line != "yes" && line != "д" && line != "да" {
			fmt.Println("▸ пропущено (потом: eval \"$(macproxy env)\" или руками)")
			return
		}
	}
	if err := UpsertBlock(rc, rcBegin, rcEnd, EnvBlock(cfg), 0o644); err != nil {
		fmt.Printf("⚠ не смог дописать %s: %v\n", rc, err)
		return
	}
	fmt.Printf("▸ env-блок дописан в %s (действует в терминале после перезапуска шелла)\n", rc)
}

func indent(s, pad string) string {
	var sb strings.Builder
	for _, l := range strings.Split(s, "\n") {
		sb.WriteString(pad + l + "\n")
	}
	return sb.String()
}

// Uninstall — полный rollback.
func Uninstall(cfg *Config, yes, purge bool) error {
	// Сначала выключаем VPN-режим (снять демон, вернуть маршруты/DNS/PAC).
	if st, _ := loadVPNState(cfg.Dir); (st != nil && st.Active) || fileExists(daemonPlistPath()) {
		if err := VPNOff(cfg); err != nil {
			fmt.Printf("⚠ vpn off: %v\n", err)
		}
	}
	for _, p := range []string{plistWatchPath(cfg), plistServePath(cfg)} {
		_ = launchctlUnload(p)
		_ = os.Remove(p)
	}
	killListeners(cfg.SocksPort)
	if err := disableAutoProxy(cfg.Service); err != nil {
		fmt.Printf("⚠ %v\n", err)
	}
	if rc := ShellRCPath(); rc != "" && HasBlock(rc, rcBegin) {
		if yes || purge || confirm(fmt.Sprintf("Вырезать env-блок из %s?", rc)) {
			if ok, err := RemoveBlock(rc, rcBegin, rcEnd); err == nil && ok {
				fmt.Printf("▸ env-блок вырезан: %s\n", rc)
			}
		}
	}
	if purge {
		if ok, err := RemoveBlock(SSHConfigPath(), sshBegin, sshEnd); err == nil && ok {
			fmt.Println("▸ ssh-блок вырезан: ~/.ssh/config")
		}
		if err := os.RemoveAll(cfg.Dir); err != nil {
			return err
		}
		fmt.Printf("▸ удалена директория %s\n", cfg.Dir)
	}
	fmt.Println("✓ uninstall завершён")
	return nil
}

// Status — read-only проверки всех слоёв. Возвращает число провалов.
func Status(cfg *Config) error {
	fails := 0
	check := func(name string, ok bool, detail string) {
		if !ok {
			fails++
		}
		mark := "✗"
		if ok {
			mark = "✓"
		}
		fmt.Printf("  %s %-28s %s\n", mark, name, detail)
	}

	vpn := vpnActive(cfg.Dir)
	if vpn {
		fmt.Println("Статус macproxy: режим VPN (TUN)")
	} else {
		fmt.Println("Статус macproxy: режим PAC")
	}
	check("LaunchAgent tunnel-watch", launchctlLoaded(labelWatch()), labelWatch())
	check("туннель слушает", len(listeners(cfg.SocksPort)) > 0, fmt.Sprintf("127.0.0.1:%d", cfg.SocksPort))
	if ip, err := socksCheck(cfg.SocksPort); err == nil {
		expect := ""
		if cfg.SSHAddr != "" && ip != cfg.SSHAddr {
			expect = fmt.Sprintf(" (ожидался %s!)", cfg.SSHAddr)
		}
		check("трафик через туннель", true, "egress IP "+ip+expect)
	} else {
		check("трафик через туннель", false, "нет ответа")
	}

	if vpn {
		if err := VPNStatus(cfg); err != nil {
			fails++
		}
	} else {
		check("LaunchAgent serve", launchctlLoaded(labelServe()), labelServe())
		if pac, err := pacServed(cfg.PACPort); err == nil && pac != "" {
			check("PAC раздаётся", true, fmt.Sprintf("http://127.0.0.1:%d/proxy.pac", cfg.PACPort))
		} else {
			check("PAC раздаётся", false, "нет ответа")
		}
		check("HTTP-прокси слушает", len(listeners(cfg.HTTPPort)) > 0, fmt.Sprintf("127.0.0.1:%d", cfg.HTTPPort))
		check("системный PAC", strings.Contains(autoProxyURL(), fmt.Sprintf(":%d", cfg.PACPort)), autoProxyURL())
	}

	if fails > 0 {
		fmt.Printf("\n%d проверок провалено. Логи: %s/logs/\n", fails, cfg.Dir)
		return fmt.Errorf("статус не чист")
	}
	if vpn {
		fmt.Println("\nVPN-режим работает.")
	} else {
		fmt.Println("\nВсё работает. Chrome: chrome://net-internals/#proxy → Re-apply settings; Safari: перезапуск.")
	}
	return nil
}

// directVerdict — как показать egress IP в тесте: в VPN-режиме трафик без
// прокси-переменных идёт через TUN и должен совпадать с IP VPS.
func directVerdict(ip, vps string, vpn bool) string {
	if !vpn {
		return "egress IP " + ip
	}
	if vps == "" {
		return "egress IP " + ip
	}
	if ip == vps {
		return "egress IP " + ip + "  ✓ совпадает с VPS"
	}
	return fmt.Sprintf("egress IP %s  ✗ ожидался %s", ip, vps)
}

// Test — туннель vs напрямую.
func Test(cfg *Config) error {
	vpn := vpnActive(cfg.Dir)
	if vpn {
		fmt.Println("Тест маршрутизации (VPN-режим):")
	} else {
		fmt.Println("Тест маршрутизации:")
	}
	if ip, err := socksCheck(cfg.SocksPort); err == nil {
		fmt.Printf("  через туннель (SOCKS %d): egress IP %s", cfg.SocksPort, ip)
		if cfg.SSHAddr != "" {
			if ip == cfg.SSHAddr {
				fmt.Print("  ✓ совпадает с VPS")
			} else {
				fmt.Printf("  ✗ ожидался %s", cfg.SSHAddr)
			}
		}
		fmt.Println()
	} else {
		return err
	}
	if vpn {
		fmt.Printf("  системный DNS: %s → %s ", cfg.Service, tunLocalAddr)
		if systemDNSUses(cfg.Service, tunLocalAddr) {
			fmt.Println("✓")
		} else {
			fmt.Println("✗ (ожидался локальный DNS-форвардер)")
		}
		ip, err := directCheck()
		if err != nil {
			return err
		}
		fmt.Printf("  через TUN (curl без прокси): %s\n", directVerdict(ip, vpsIP(cfg), true))
	} else {
		if ip, err := httpProxyCheck(cfg.HTTPPort); err == nil {
			fmt.Printf("  через HTTP-прокси (%d): egress IP %s\n", cfg.HTTPPort, ip)
		} else {
			fmt.Printf("  ✗ HTTP-прокси (%d): %v\n", cfg.HTTPPort, err)
		}
		ip, err := directCheck()
		if err != nil {
			return err
		}
		fmt.Printf("  напрямую (.ru и прочее DIRECT): %s\n", directVerdict(ip, "", false))
	}

	out, err := run("curl", "--noproxy", "*", "-sS", "-o", os.DevNull, "-w", "%{http_code}", "--max-time", "10", "https://ya.ru")
	if err != nil {
		fmt.Printf("  ✗ .ru напрямую не отвечает: %v\n", err)
	} else {
		fmt.Printf("  https://ya.ru напрямую: HTTP %s ✓\n", strings.TrimSpace(out))
	}
	return nil
}

// Start/Stop/Restart — управление обоими агентами.
func Start(cfg *Config) error {
	for _, f := range []string{"proxy.pac", "tunnel-watch.sh"} {
		if _, err := os.Stat(filepath.Join(cfg.Dir, f)); err != nil {
			return fmt.Errorf("файлы не установлены — сначала `macproxy install`")
		}
	}
	for _, p := range []string{plistWatchPath(cfg), plistServePath(cfg)} {
		if err := launchctlLoad(p); err != nil {
			return err
		}
	}
	fmt.Println("✓ агенты загружены; туннель поднимет tunnel-watch за ~10 сек")
	return nil
}

func Stop(cfg *Config) error {
	for _, p := range []string{plistWatchPath(cfg), plistServePath(cfg)} {
		_ = launchctlUnload(p)
	}
	killListeners(cfg.SocksPort)
	fmt.Println("✓ остановлено (агенты выгружены, ssh убит)")
	return nil
}

func Restart(cfg *Config) error {
	if err := Stop(cfg); err != nil {
		return err
	}
	time.Sleep(time.Second)
	return Start(cfg)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func confirm(q string) bool {
	fmt.Printf("%s [y/N] ", q)
	r := bufio.NewReader(os.Stdin)
	line, _ := r.ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes" || line == "д" || line == "да"
}
