package macproxy

import (
	"os"
	"strings"
	"testing"
)

func TestVPNStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if st, err := loadVPNState(dir); err != nil || st != nil {
		t.Fatalf("пустой state: st=%v err=%v", st, err)
	}
	want := &vpnState{
		Active:      true,
		Service:     "Wi-Fi",
		Gateway:     "192.168.3.1",
		Iface:       "en0",
		OrigDNS:     []string{"1.1.1.1"},
		DirectHosts: []string{"5.255.255.242"},
	}
	if err := saveVPNState(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadVPNState(dir)
	if err != nil || got == nil {
		t.Fatalf("load: %v %v", got, err)
	}
	if !got.Active || got.Service != want.Service || got.Gateway != want.Gateway ||
		got.Iface != want.Iface || strings.Join(got.OrigDNS, ",") != "1.1.1.1" ||
		strings.Join(got.DirectHosts, ",") != "5.255.255.242" {
		t.Fatalf("state не совпал: %+v", got)
	}
	if !vpnActive(dir) {
		t.Fatal("vpnActive=false для активного state")
	}
	want.Active = false
	if err := saveVPNState(dir, want); err != nil {
		t.Fatal(err)
	}
	if vpnActive(dir) {
		t.Fatal("vpnActive=true после Active=false")
	}
	// атомарная запись не оставляет .tmp
	if _, err := os.Stat(vpnStatePath(dir) + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("остался .tmp файл")
	}
}

func TestRenderDaemonPlist(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Dir = "/Users/test/.macproxy"
	xml, err := RenderDaemonPlist(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		labelTun(),
		"/Users/test/.macproxy/bin/macproxy",
		"<string>tun</string>",
		"<string>--dir</string>",
		"<string>/Users/test/.macproxy</string>",
		"<key>RunAtLoad</key>",
		"<key>KeepAlive</key>",
		"/Users/test/.macproxy/logs/tun.log",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("в plist нет %q:\n%s", want, xml)
		}
	}
}

func TestParseRouteIntercepted(t *testing.T) {
	out := `Destination        Gateway            Flags               Netif Expire
0/1                utun4              UScg                utun4
default            192.168.3.1        UGScg                 en0
128.0/1            utun4              USc                 utun4
`
	if !parseRouteIntercepted(out, "utun4") {
		t.Fatal("должен найти 0/1 → utun4")
	}
	if parseRouteIntercepted(out, "utun5") {
		t.Fatal("не должно быть utun5")
	}
	if parseRouteIntercepted("default 192.168.3.1 UGScg en0\n", "utun4") {
		t.Fatal("без /1 не должно срабатывать")
	}
}
