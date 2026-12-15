// macproxy — one-binary setup for the "ru direct / rest via SSH SOCKS tunnel" scheme.
//
//	install   — ssh bootstrap + PAC + LaunchAgents (tunnel watchdog, PAC server) + system proxy
//	uninstall — full rollback [--purge removes ~/.macproxy and the ssh block]
//	status    — read-only checks
//	test      — tunnel IP vs direct IP
//	start/stop/restart
//	serve     — serves the generated proxy.pac over HTTP + HTTP proxy → SOCKS tunnel
//	vpn on|off|status — TUN-режим через LaunchDaemon (root), отключение/возврат PAC
//	tun       — foreground TUN-движок под sudo (отладка)
//	print-pac — prints the generated PAC
//	env       — prints `export https_proxy=...` for the shell (CLI utilities)
//	flows     — таблица активных соединений движка (мониторинг)
//	ui        — открыть веб-мониторинг в браузере [--no-open]
package main

import (
	"flag"
	"fmt"
	"os"

	"macproxy/internal/macproxy"
)

func usage() {
	fmt.Print(`macproxy — установка/управление схемой «.ru напрямую, остальное через SSH-туннель»

Команды:
  install     [--ssh-addr IP --ssh-user USER] [--ssh-host ALIAS] [--gen-key]
              [--ru-zones list] [--direct-domains list] [--socks-port P] [--pac-port P] [--http-port P]
              [--service Wi-Fi] [--dir ~/.macproxy] [--yes] [--no-env]
  uninstall   [--purge] [--yes]
  status
  test
  start | stop | restart
  vpn on | vpn off | vpn status — VPN-режим (TUN поверх SSH, LaunchDaemon, нужен sudo)
  serve
  tun         — foreground TUN-движок под sudo (VPN-режим: сплит ru/не-ru, свой DNS)
  print-pac
  env         — напечатать export-строки для шелла (eval "$(macproxy env)")
  flows       — таблица активных соединений движка (мониторинг)
  ui          — открыть веб-мониторинг в браузере (--no-open: только напечатать URL)

Смена VPS: просто повтори install с новым --ssh-addr/--ssh-user.
Подробности: README.md
`)
	os.Exit(2)
}

var knownCmds = map[string]bool{
	"install": true, "uninstall": true, "status": true, "test": true,
	"start": true, "stop": true, "restart": true, "serve": true, "tun": true,
	"print-pac": true, "env": true, "help": true, "vpn": true, "flows": true,
	"ui": true,
}

// subcommand — ищет подкоманду в любом месте (флаги можно писать и до неё).
func subcommand() string {
	for _, a := range os.Args[1:] {
		if knownCmds[a] {
			return a
		}
	}
	return ""
}

func main() {
	cmd := subcommand()
	if cmd == "" || cmd == "help" || len(os.Args) < 2 {
		usage()
	}
	// переставляем: cmd вторым элементом, остальные аргументы следом
	rest := []string{os.Args[0], cmd}
	for _, a := range os.Args[1:] {
		if a != cmd {
			rest = append(rest, a)
		}
	}
	if cmd == "vpn" {
		// действие (on/off/status) переносим в конец, чтобы флаги разбирались до него
		for i := 2; i < len(rest); i++ {
			if rest[i] == "on" || rest[i] == "off" || rest[i] == "status" {
				action := rest[i]
				rest = append(rest[:i], rest[i+1:]...)
				rest = append(rest, action)
				break
			}
		}
	}
	os.Args = rest
	cfg := macproxy.DefaultConfig()

	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.StringVar(&cfg.SSHAddr, "ssh-addr", "", "IP VPS (например 194.154.29.170)")
	fs.StringVar(&cfg.SSHUser, "ssh-user", "root", "пользователь на VPS")
	fs.StringVar(&cfg.SSHHost, "ssh-host", cfg.SSHHost, "алиас в ~/.ssh/config")
	fs.IntVar(&cfg.SocksPort, "socks-port", cfg.SocksPort, "порт SOCKS5-туннеля")
	fs.IntVar(&cfg.PACPort, "pac-port", cfg.PACPort, "порт HTTP-сервера PAC")
	fs.IntVar(&cfg.HTTPPort, "http-port", cfg.HTTPPort, "порт HTTP-прокси → SOCKS5 (для env)")
	fs.StringVar(&cfg.Service, "service", cfg.Service, "сетевой сервис macOS (Wi-Fi, Ethernet...)")
	fs.StringVar(&cfg.RuZones, "ru-zones", cfg.RuZones, "зоны напрямую через запятую")
	fs.StringVar(&cfg.DirectDomains, "direct-domains", "", "доп. хосты/суффиксы напрямую через запятую")
	dir := fs.String("dir", cfg.Dir, "рантайм-директория")
	genKey := fs.Bool("gen-key", false, "сгенерировать ssh-ключ, если его нет")
	yes := fs.Bool("yes", false, "не спрашивать подтверждений")
	noEnv := fs.Bool("no-env", false, "не трогать rc-файл шелла")
	purge := fs.Bool("purge", false, "(uninstall) удалить всё: ~/.macproxy и ssh-блок")
	noOpen := fs.Bool("no-open", false, "(ui) не открывать браузер, только напечатать URL")
	fs.Usage = usage

	// значения из ~/.macproxy/config перекрывают дефолты, флаги перекрывают config
	loadThenFlags(fs, cfg, dir)

	switch cmd {
	case "install":
		must(fs.Parse(os.Args[2:]))
		if err := macproxy.Install(cfg, *genKey, *yes, *noEnv); err != nil {
			die(err)
		}
	case "uninstall":
		must(fs.Parse(os.Args[2:]))
		if err := macproxy.Uninstall(cfg, *yes, *purge); err != nil {
			die(err)
		}
	case "status":
		must(fs.Parse(os.Args[2:]))
		if err := macproxy.Status(cfg); err != nil {
			os.Exit(1)
		}
	case "test":
		must(fs.Parse(os.Args[2:]))
		if err := macproxy.Test(cfg); err != nil {
			die(err)
		}
	case "start":
		must(fs.Parse(os.Args[2:]))
		dieIf(macproxy.Start(cfg))
	case "stop":
		must(fs.Parse(os.Args[2:]))
		dieIf(macproxy.Stop(cfg))
	case "restart":
		must(fs.Parse(os.Args[2:]))
		dieIf(macproxy.Restart(cfg))
	case "vpn":
		must(fs.Parse(os.Args[2:]))
		switch fs.Arg(0) {
		case "on":
			dieIf(macproxy.VPNOn(cfg))
		case "off":
			dieIf(macproxy.VPNOff(cfg))
		case "status":
			if err := macproxy.VPNStatus(cfg); err != nil {
				os.Exit(1)
			}
		default:
			die(fmt.Errorf("используй: macproxy vpn on|off|status"))
		}
	case "tun":
		must(fs.Parse(os.Args[2:]))
		dieIf(macproxy.RunTun(cfg))
	case "serve":
		must(fs.Parse(os.Args[2:]))
		dieIf(macproxy.Serve(cfg))
	case "print-pac":
		must(fs.Parse(os.Args[2:]))
		pac, err := macproxy.RenderPAC(cfg)
		dieIf(err)
		fmt.Print(pac)
	case "env":
		must(fs.Parse(os.Args[2:]))
		fmt.Println(macproxy.EnvBlock(cfg))
	case "flows":
		must(fs.Parse(os.Args[2:]))
		dieIf(macproxy.Flows(cfg))
	case "ui":
		must(fs.Parse(os.Args[2:]))
		dieIf(macproxy.UI(cfg, *noOpen))
	default:
		usage()
	}
}

func loadThenFlags(fs *flag.FlagSet, cfg *macproxy.Config, dir *string) {
	must(fs.Parse(os.Args[2:])) // 1-й проход: вычисляем flags и dir
	cfg.Dir = *dir
	loaded, err := macproxy.LoadConfig(cfg.Dir)
	must(err)
	merge(loaded, cfg)
	must(fs.Parse(os.Args[2:])) // 2-й проход: флаги перекрывают config
	cfg.Dir = *dir
	if err := cfg.Validate(); err != nil {
		die(err)
	}
}

// merge: в cfg записываются непустые значения из loaded (кроме Dir).
func merge(from, to *macproxy.Config) {
	s := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	i := func(a, b int) int {
		if a > 0 {
			return a
		}
		return b
	}
	to.SSHAddr = s(from.SSHAddr, to.SSHAddr)
	to.SSHUser = s(from.SSHUser, to.SSHUser)
	to.SSHHost = s(from.SSHHost, to.SSHHost)
	to.SocksPort = i(from.SocksPort, to.SocksPort)
	to.PACPort = i(from.PACPort, to.PACPort)
	to.HTTPPort = i(from.HTTPPort, to.HTTPPort)
	to.Service = s(from.Service, to.Service)
	to.RuZones = s(from.RuZones, to.RuZones)
	to.DirectDomains = s(from.DirectDomains, to.DirectDomains)
}

func must(err error) {
	if err != nil {
		die(err)
	}
}

func dieIf(err error) {
	if err != nil {
		die(err)
	}
}

func die(err error) {
	fmt.Fprintf(os.Stderr, "✗ %v\n", err)
	os.Exit(1)
}
