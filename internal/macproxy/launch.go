package macproxy

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"strings"
)

func run(name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	out, err := c.CombinedOutput()
	return string(out), err
}

// ---- launchctl / plist ----

func sanitizeUser() string {
	u, _ := user.Current()
	name := u.Username
	re := regexp.MustCompile(`[^a-zA-Z0-9._-]`)
	name = re.ReplaceAllString(name, "")
	if name == "" {
		name = "user"
	}
	return name
}

func labelWatch() string   { return "com." + sanitizeUser() + ".macproxy.tunnel-watch" }
func labelServe() string   { return "com." + sanitizeUser() + ".macproxy.serve" }
func launchAgents() string { return "Library/LaunchAgents" }

func plistWatchPath(cfg *Config) string {
	return fmt.Sprintf("%s/%s.plist", launchAgents(), labelWatch())
}
func plistServePath(cfg *Config) string {
	return fmt.Sprintf("%s/%s.plist", launchAgents(), labelServe())
}

func escXML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func plistXML(label string, args []string, logOut, logErr string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
`, escXML(label))
	for _, a := range args {
		fmt.Fprintf(&sb, "\t\t<string>%s</string>\n", escXML(a))
	}
	fmt.Fprintf(&sb, `	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, escXML(logOut), escXML(logErr))
	return sb.String()
}

func launchctlLoad(path string) error {
	_, _ = run("launchctl", "unload", path) // перезалить, если уже загружен
	out, err := run("launchctl", "load", "-w", path)
	if err != nil {
		return fmt.Errorf("launchctl load %s: %v\n%s", path, err, out)
	}
	return nil
}

func launchctlUnload(path string) error {
	out, err := run("launchctl", "unload", path)
	if err != nil {
		return fmt.Errorf("launchctl unload %s: %v\n%s", path, err, out)
	}
	return nil
}

func launchctlLoaded(label string) bool {
	_, err := run("launchctl", "list", label)
	return err == nil
}

// ---- сеть ----

func listeners(port int) []string {
	out, err := run("lsof", "-nP", "-iTCP:"+fmt.Sprint(port), "-sTCP:LISTEN", "-t")
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}
	var pids []string
	for _, l := range strings.Fields(out) {
		pids = append(pids, l)
	}
	return pids
}

func killListeners(port int) {
	for _, pid := range listeners(port) {
		_, _ = run("kill", pid)
	}
}

func setAutoProxy(service, url string) error {
	out, err := run("networksetup", "-setautoproxyurl", service, url)
	if err != nil {
		return fmt.Errorf("networksetup: %v\n%s", err, out)
	}
	return nil
}

// disableAutoProxy — выключает авто-прокси на сервисе (проверяем через scutil).
func disableAutoProxy(service string) error {
	if err := setAutoProxy(service, "off"); err != nil {
		return err
	}
	if strings.Contains(autoProxyURL(), "http") {
		// некоторые версии macOS не понимают "off" — ставим пустой URL
		return setAutoProxy(service, " ")
	}
	return nil
}

func autoProxyURL() string {
	out, err := run("scutil", "--proxy")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "ProxyAutoConfigURLString") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				return strings.TrimSpace(parts[1])
			}
		}
	}
	return ""
}

// ---- проверки живости ----

func socksCheck(port int) (string, error) {
	out, err := run("curl", "-sS", "--max-time", "10",
		"--socks5-hostname", fmt.Sprintf("127.0.0.1:%d", port), "https://api.ipify.org")
	if err != nil {
		return "", fmt.Errorf("curl через туннель: %v\n%s", err, out)
	}
	return strings.TrimSpace(out), nil
}

func directCheck() (string, error) {
	out, err := run("curl", "--noproxy", "*", "-sS", "--max-time", "10", "https://api.ipify.org")
	if err != nil {
		return "", fmt.Errorf("curl напрямую: %v\n%s", err, out)
	}
	return strings.TrimSpace(out), nil
}

func httpProxyCheck(port int) (string, error) {
	out, err := run("curl", "-sS", "--max-time", "10",
		"-x", fmt.Sprintf("http://127.0.0.1:%d", port), "https://api.ipify.org")
	if err != nil {
		return "", fmt.Errorf("curl через HTTP-прокси: %v\n%s", err, out)
	}
	return strings.TrimSpace(out), nil
}

func pacServed(port int) (string, error) {
	out, err := run("curl", "-sS", "--max-time", "5", fmt.Sprintf("http://127.0.0.1:%d/proxy.pac", port))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// copySelf — атомарная замена бинаря (tmp + rename). Перезапись существующего
// файла на месте, пока он запущен/подписан ad-hoc, на macOS 26 даёт
// SIGKILL (Code Signature Invalid) при следующем запуске — новый inode решает.
func copySelf(dst string) error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	if src == dst {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := WriteFilePerm(tmp, data, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
