package macproxy

import (
	"os"
	"strings"
	"testing"
)

func osRead(path string) (string, error) {
	b, err := os.ReadFile(path)
	return string(b), err
}

func osWrite(path, data string) error {
	return os.WriteFile(path, []byte(data), 0o644)
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func stringsCount(s, sub string) int { return strings.Count(s, sub) }

func TestZonesRegex(t *testing.T) {
	got, err := ZonesRegex("ru, su ,xn--p1ai")
	if err != nil {
		t.Fatal(err)
	}
	if want := `\.(ru|su|xn--p1ai)`; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if _, err := ZonesRegex("ru;bad"); err == nil {
		t.Fatal("ожидай ошибку на недопустимых символах")
	}
	if _, err := ZonesRegex("  "); err == nil {
		t.Fatal("ожидай ошибку на пустом списке")
	}
}

func TestDirectDomainsJS(t *testing.T) {
	got, err := DirectDomainsJS(" Telegram.org , .whatsapp.net")
	if err != nil {
		t.Fatal(err)
	}
	if want := `"telegram.org", "whatsapp.net"`; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got, _ = DirectDomainsJS(""); got != `""` {
		t.Fatalf("пустой список должен дать %q, got %q", `""`, got)
	}
}

func TestBlockUpsertRemove(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/rc"
	if err := UpsertBlock(path, "B >>>", "<<< B", "alpha=1", 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpsertBlock(path, "B >>>", "<<< B", "alpha=2\nbeta=3", 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := osRead(path)
	if stringsCount(b, "B >>>") != 1 || !contains(b, "alpha=2") || contains(b, "alpha=1") {
		t.Fatalf("блок должен обновиться без дублей:\n%s", b)
	}
	if !HasBlock(path, "B >>>") {
		t.Fatal("HasBlock=false")
	}
	removed, err := RemoveBlock(path, "B >>>", "<<< B")
	if err != nil || !removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	if b, _ = osRead(path); contains(b, "B >>>") || contains(b, "alpha=2") {
		t.Fatalf("блок должен быть вырезан:\n%s", b)
	}
}

func TestDirectVerdict(t *testing.T) {
	cases := []struct {
		name string
		ip   string
		vps  string
		vpn  bool
		want string
	}{
		{"pac-режим", "195.170.200.111", "149.33.55.127", false, "egress IP 195.170.200.111"},
		{"vpn совпал", "149.33.55.127", "149.33.55.127", true, "egress IP 149.33.55.127  ✓ совпадает с VPS"},
		{"vpn не совпал", "195.170.200.111", "149.33.55.127", true, "egress IP 195.170.200.111  ✗ ожидался 149.33.55.127"},
		{"vpn без vps", "149.33.55.127", "", true, "egress IP 149.33.55.127"},
	}
	for _, c := range cases {
		if got := directVerdict(c.ip, c.vps, c.vpn); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestPreservesForeignContent(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/rc"
	osWrite(path, "# my stuff\nalias ll='ls -la'\n")
	if err := UpsertBlock(path, "B >>>", "<<< B", "export FOO=1", 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := osRead(path)
	if !contains(b, "alias ll='ls -la'") || !contains(b, "export FOO=1") {
		t.Fatalf("чужой контент потерян:\n%s", b)
	}
}
