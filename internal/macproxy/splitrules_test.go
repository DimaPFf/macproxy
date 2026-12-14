package macproxy

import "testing"

func TestSplitRules(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DirectDomains = "example.com,.corp.net"
	r := newSplitRules(cfg)
	cases := []struct {
		name string
		want bool
	}{
		{"ya.ru.", true},
		{"YA.RU", true},
		{"sub.ya.ru.", true},
		{"youtube.com.", false},
		{"notru.com.", false},
		{"example.com.", true},
		{"sub.example.com.", true},
		{"notexample.com.", false},
		{"a.corp.net.", true},
		{"localhost", true},
		{"printer.local.", true},
		{"", false},
	}
	for _, c := range cases {
		if got := r.isDirect(c.name); got != c.want {
			t.Fatalf("isDirect(%q) = %v, хочу %v", c.name, got, c.want)
		}
	}
}
