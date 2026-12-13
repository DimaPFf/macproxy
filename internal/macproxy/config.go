package macproxy

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config — все параметры установки. Источник: флаги CLI > файл ~/.macproxy/config > дефолты.
type Config struct {
	SSHAddr       string // IP VPS (пусто → хост-алиас уже должен быть в ~/.ssh/config)
	SSHUser       string // пользователь на VPS
	SSHHost       string // алиас в ~/.ssh/config
	SocksPort     int    // порт SOCKS5-туннеля (127.0.0.1)
	PACPort       int    // порт локального HTTP-сервера PAC
	HTTPPort      int    // порт локального HTTP-прокси → SOCKS5 (для Bun/OpenCode и прочих, кто не умеет socks в env)
	Service       string // сетевой сервис macOS (Wi-Fi, Ethernet...)
	RuZones       string // зоны напрямую: "ru,su,xn--p1ai"
	DirectDomains string // доп. хосты/суффиксы напрямую через запятую
	Dir           string // рантайм-директория (~/.macproxy)
}

const (
	defaultSSHHost = "proxysrv"
	defaultSocks   = 1080
	defaultPAC     = 8765
	defaultHTTP    = 8118
	defaultService = "Wi-Fi"
	defaultZones   = "ru,su,xn--p1ai"
)

func DefaultConfig() *Config {
	home, _ := os.UserHomeDir()
	return &Config{
		SSHHost:   defaultSSHHost,
		SocksPort: defaultSocks,
		PACPort:   defaultPAC,
		HTTPPort:  defaultHTTP,
		Service:   defaultService,
		RuZones:   defaultZones,
		Dir:       filepath.Join(home, ".macproxy"),
	}
}

func configPath(dir string) string { return filepath.Join(dir, "config") }

// LoadConfig читает ~/.macproxy/config (если есть).
func LoadConfig(dir string) (*Config, error) {
	cfg := DefaultConfig()
	cfg.Dir = dir
	b, err := os.ReadFile(configPath(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "SSH_ADDR":
			cfg.SSHAddr = v
		case "SSH_USER":
			cfg.SSHUser = v
		case "SSH_HOST":
			cfg.SSHHost = v
		case "SOCKS_PORT":
			cfg.SocksPort, _ = strconv.Atoi(v)
		case "PAC_PORT":
			cfg.PACPort, _ = strconv.Atoi(v)
		case "HTTP_PORT":
			cfg.HTTPPort, _ = strconv.Atoi(v)
		case "SERVICE":
			cfg.Service = v
		case "RU_ZONES":
			cfg.RuZones = v
		case "DIRECT_DOMAINS":
			cfg.DirectDomains = v
		}
	}
	return cfg, nil
}

// SaveConfig пишет текущие значения в ~/.macproxy/config.
func SaveConfig(cfg *Config) error {
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Сгенерирован macproxy. Правится через `macproxy install --flag ...`.\n")
	fmt.Fprintf(&sb, "SSH_ADDR=%s\n", cfg.SSHAddr)
	fmt.Fprintf(&sb, "SSH_USER=%s\n", cfg.SSHUser)
	fmt.Fprintf(&sb, "SSH_HOST=%s\n", cfg.SSHHost)
	fmt.Fprintf(&sb, "SOCKS_PORT=%d\n", cfg.SocksPort)
	fmt.Fprintf(&sb, "PAC_PORT=%d\n", cfg.PACPort)
	fmt.Fprintf(&sb, "HTTP_PORT=%d\n", cfg.HTTPPort)
	fmt.Fprintf(&sb, "SERVICE=%s\n", cfg.Service)
	fmt.Fprintf(&sb, "RU_ZONES=%s\n", cfg.RuZones)
	fmt.Fprintf(&sb, "DIRECT_DOMAINS=%s\n", cfg.DirectDomains)
	return os.WriteFile(configPath(cfg.Dir), []byte(sb.String()), 0o644)
}

// Validate — базовые проверки перед установкой.
func (c *Config) Validate() error {
	if c.SSHHost == "" {
		return fmt.Errorf("SSH_HOST пуст: укажи --ssh-host")
	}
	if c.SocksPort <= 0 || c.SocksPort > 65535 || c.PACPort <= 0 || c.PACPort > 65535 || c.HTTPPort <= 0 || c.HTTPPort > 65535 {
		return fmt.Errorf("некорректные порты: socks=%d pac=%d http=%d", c.SocksPort, c.PACPort, c.HTTPPort)
	}
	if c.Service == "" {
		return fmt.Errorf("SERVICE пуст: укажи --service (Wi-Fi / Ethernet...)")
	}
	if _, err := ZonesRegex(c.RuZones); err != nil {
		return err
	}
	if _, err := DirectDomainsJS(c.DirectDomains); err != nil {
		return err
	}
	return nil
}
