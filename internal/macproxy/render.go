package macproxy

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed assets
var assetsFS embed.FS

type pacData struct {
	RuZonesRegex    string
	DirectDomainsJS string
	SocksPort       int
}

type watchData struct {
	Dir       string
	SSHHost   string
	SocksPort int
}

// RenderPAC — рендер proxy.pac из шаблона.
func RenderPAC(cfg *Config) (string, error) {
	zr, err := ZonesRegex(cfg.RuZones)
	if err != nil {
		return "", err
	}
	dom, err := DirectDomainsJS(cfg.DirectDomains)
	if err != nil {
		return "", err
	}
	tmpl := template.Must(template.ParseFS(assetsFS, "assets/proxy.pac.tmpl"))
	var sb strings.Builder
	if err := tmpl.Execute(&sb, pacData{
		RuZonesRegex:    zr,
		DirectDomainsJS: dom,
		SocksPort:       cfg.SocksPort,
	}); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// RenderWatch — рендер tunnel-watch.sh из шаблона.
func RenderWatch(cfg *Config) (string, error) {
	tmpl := template.Must(template.ParseFS(assetsFS, "assets/tunnel-watch.sh.tmpl"))
	var sb strings.Builder
	if err := tmpl.Execute(&sb, watchData{
		Dir:       cfg.Dir,
		SSHHost:   cfg.SSHHost,
		SocksPort: cfg.SocksPort,
	}); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// RenderDaemonPlist — LaunchDaemon (root) для `macproxy tun --dir <dir>`.
func RenderDaemonPlist(cfg *Config) (string, error) {
	bin := filepath.Join(cfg.Dir, "bin", "macproxy")
	logPath := filepath.Join(cfg.Dir, "logs", "tun.log")
	return plistXML(labelTun(),
		[]string{bin, "tun", "--dir", cfg.Dir},
		logPath, logPath), nil
}

// ZonesRegex: "ru,su,xn--p1ai" → `\.(ru|su|xn--p1ai)`.
func ZonesRegex(zones string) (string, error) {
	var parts []string
	for _, z := range strings.Split(zones, ",") {
		z = strings.ToLower(strings.TrimSpace(z))
		if z == "" {
			continue
		}
		if !validLabel(z) {
			return "", fmt.Errorf("некорректная зона %q (только a-z, 0-9, -)", z)
		}
		parts = append(parts, z)
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("пустой список зон")
	}
	return `\.(` + strings.Join(parts, "|") + `)`, nil
}

// DirectDomainsJS: "a.com,b.org" → `"a.com", "b.org"`.
func DirectDomainsJS(domains string) (string, error) {
	var parts []string
	for _, d := range strings.Split(domains, ",") {
		d = strings.ToLower(strings.TrimSpace(d))
		d = strings.TrimPrefix(d, ".")
		if d == "" {
			continue
		}
		if !validLabel(d) && !strings.Contains(d, ".") {
			return "", fmt.Errorf("некорректный домен %q", d)
		}
		parts = append(parts, d)
	}
	return `"` + strings.Join(parts, `", "`) + `"`, nil
}

func validLabel(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

// WriteFilePerm — запись файла с правами (mkdir родители).
func WriteFilePerm(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(parentDir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, perm)
}

func parentDir(p string) string {
	i := strings.LastIndexAny(p, "/\\")
	if i <= 0 {
		return "."
	}
	return p[:i]
}
