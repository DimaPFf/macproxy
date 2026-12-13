package macproxy

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	sshBegin   = "# >>> macproxy ssh >>>"
	sshEnd     = "# <<< macproxy ssh <<<"
	rcBegin    = "# >>> macproxy >>>"
	rcEnd      = "# <<< macproxy <<<"
	keyDefault = ".ssh/id_ed25519"
)

func home() string { h, _ := os.UserHomeDir(); return h }

func SSHConfigPath() string { return filepath.Join(home(), ".ssh", "config") }
func KeyPath() string       { return filepath.Join(home(), keyDefault) }

// UpsertSSHConfig — пишет/обновляет Host-блок в ~/.ssh/config. true = файл изменён.
func UpsertSSHConfig(cfg *Config) (bool, error) {
	if cfg.SSHAddr == "" {
		return false, nil
	}
	dup, err := HostOutsideBlock(SSHConfigPath(), cfg.SSHHost, sshBegin)
	if err != nil {
		return false, err
	}
	if dup {
		fmt.Printf("⚠ в ~/.ssh/config уже есть запись Host %s вне блока macproxy — не трогаю её, туннель пойдёт через неё\n", cfg.SSHHost)
		return false, nil
	}
	content := fmt.Sprintf(`Host %s
    HostName %s
    User %s
    IdentityFile ~/.ssh/id_ed25519
    ServerAliveInterval 15
    ServerAliveCountMax 3
    TCPKeepAlive yes`, cfg.SSHHost, cfg.SSHAddr, cfg.SSHUser)
	if err := UpsertBlock(SSHConfigPath(), sshBegin, sshEnd, content, 0o600); err != nil {
		return false, err
	}
	return true, nil
}

// EnsureKey — убеждается, что есть ключ ~/.ssh/id_ed25519; генерит, если нет.
// Возвращает (публичный ключ, сгенерирован_сейчас, ошибка).
func EnsureKey(generate bool) (pub string, created bool, err error) {
	if _, e := os.Stat(KeyPath()); e == nil {
		pubB, e2 := os.ReadFile(KeyPath() + ".pub")
		if e2 != nil {
			return "", false, fmt.Errorf("ключ есть, но нет %s.pub: запусти ssh-keygen", KeyPath())
		}
		return string(pubB), false, nil
	}
	if !generate {
		return "", false, nil
	}
	if err := os.MkdirAll(filepath.Dir(KeyPath()), 0o700); err != nil {
		return "", false, err
	}
	if out, e := run("ssh-keygen", "-t", "ed25519", "-N", "", "-f", KeyPath(), "-C", "macproxy"); e != nil {
		return "", false, fmt.Errorf("ssh-keygen: %v\n%s", e, out)
	}
	pubB, e := os.ReadFile(KeyPath() + ".pub")
	if e != nil {
		return "", false, e
	}
	return string(pubB), true, nil
}

// SSHPreflight — тест: пускает ли VPS по ключу (без интерактива).
func SSHPreflight(cfg *Config) error {
	out, err := run("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
		"-o", "StrictHostKeyChecking=accept-new", cfg.SSHHost, "true")
	if err != nil {
		return fmt.Errorf("ssh %s недоступен: %v\n%s", cfg.SSHHost, err, out)
	}
	return nil
}

// EnvBlock — экспорт прокси-переменных для шелла.
// HTTP-прокси (а не socks5h): Bun/OpenCode и ряд других инструментов не понимают SOCKS в env.
// Семантика та же — DNS резолвится на стороне VPS (CONNECT передаёт имя хоста).
func EnvBlock(cfg *Config) string {
	return fmt.Sprintf(`export https_proxy=http://127.0.0.1:%d
export all_proxy=http://127.0.0.1:%d
export no_proxy=localhost,127.0.0.1,::1`, cfg.HTTPPort, cfg.HTTPPort)
}

// ShellRCPath — rc-файл под текущий шелл ("", если шелл не zsh/bash).
func ShellRCPath() string {
	sh := filepath.Base(os.Getenv("SHELL"))
	switch sh {
	case "bash":
		return filepath.Join(home(), ".bash_profile")
	case "zsh", "": // дефолт macOS — zsh
		return filepath.Join(home(), ".zshrc")
	default:
		return ""
	}
}
