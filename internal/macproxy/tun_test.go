package macproxy

import (
	"reflect"
	"testing"
)

func TestPickNewTun(t *testing.T) {
	before := map[string]bool{"en0": true, "utun0": true, "lo0": true}
	after := map[string]bool{"en0": true, "utun0": true, "utun3": true, "lo0": true}
	if got := pickNewTun(before, after); got != "utun3" {
		t.Fatalf("pickNewTun = %q, хочу utun3", got)
	}
	if got := pickNewTun(before, before); got != "" {
		t.Fatalf("pickNewTun без нового интерфейса = %q, хочу пусто", got)
	}
	// новый не-utun интерфейс не подходит
	if got := pickNewTun(before, map[string]bool{"en5": true}); got != "" {
		t.Fatalf("pickNewTun(en5) = %q, хочу пусто", got)
	}
}

func TestParseNetstatDefault(t *testing.T) {
	// /1-маршруты перехвата присутствуют — строка default не должна меняться
	out := `Routing tables

Internet:
Destination        Gateway            Flags               Netif Expire
default            192.168.3.1        UGScg                 en0
0/1                link#18            UCS                  utun4
128.0/1            link#18            UCS                  utun4
169.254            link#15            UCS                   en0      !
`
	gw, iface := parseNetstatDefault(out)
	if gw != "192.168.3.1" || iface != "en0" {
		t.Fatalf("parseNetstatDefault = %q, %q; хочу 192.168.3.1, en0", gw, iface)
	}
	// default через link# (не IP) пропускаем, берём следующий с IP-шлюзом
	out = "default            link#15            UCS                   en0\ndefault            10.0.0.1           UGSc                  en1\n"
	if gw, iface := parseNetstatDefault(out); gw != "10.0.0.1" || iface != "en1" {
		t.Fatalf("parseNetstatDefault(link#) = %q, %q; хочу 10.0.0.1, en1", gw, iface)
	}
	if gw, _ := parseNetstatDefault("мусор"); gw != "" {
		t.Fatalf("parseNetstatDefault(мусор) = %q, хочу пусто", gw)
	}
}

func TestRouteArgs(t *testing.T) {
	cases := []struct {
		r   route
		add []string
		del []string
	}{
		{
			route{dest: "1.2.3.4", host: true, gw: "192.168.1.1"},
			[]string{"-n", "add", "-host", "1.2.3.4", "192.168.1.1"},
			[]string{"-n", "delete", "-host", "1.2.3.4"},
		},
		{
			route{dest: "10.0.0.0/8", gw: "192.168.1.1"},
			[]string{"-n", "add", "-net", "10.0.0.0/8", "192.168.1.1"},
			[]string{"-n", "delete", "-net", "10.0.0.0/8"},
		},
		{
			route{dest: "0.0.0.0/1", iface: "utun4"},
			[]string{"-n", "add", "-net", "0.0.0.0/1", "-interface", "utun4"},
			[]string{"-n", "delete", "-net", "0.0.0.0/1"},
		},
	}
	for _, c := range cases {
		if got := c.r.addArgs(); !reflect.DeepEqual(got, c.add) {
			t.Fatalf("addArgs(%+v) = %v, хочу %v", c.r, got, c.add)
		}
		if got := c.r.delArgs(); !reflect.DeepEqual(got, c.del) {
			t.Fatalf("delArgs(%+v) = %v, хочу %v", c.r, got, c.del)
		}
	}
}

func TestTunRoutes(t *testing.T) {
	ex := tunExceptionRoutes("1.2.3.4", "192.168.1.1")
	want := []route{
		{dest: "1.2.3.4", host: true, gw: "192.168.1.1"},
		{dest: "10.0.0.0/8", gw: "192.168.1.1"},
		{dest: "172.16.0.0/12", gw: "192.168.1.1"},
		{dest: "192.168.0.0/16", gw: "192.168.1.1"},
	}
	if !reflect.DeepEqual(ex, want) {
		t.Fatalf("tunExceptionRoutes = %+v, хочу %+v", ex, want)
	}
	if got := tunExceptionRoutes("", "192.168.1.1"); len(got) != 3 {
		t.Fatalf("tunExceptionRoutes без VPS = %+v, хочу 3 LAN-исключения", got)
	}
	in := tunInterceptRoutes("utun4")
	wantIn := []route{
		{dest: "0.0.0.0/1", iface: "utun4"},
		{dest: "128.0.0.0/1", iface: "utun4"},
	}
	if !reflect.DeepEqual(in, wantIn) {
		t.Fatalf("tunInterceptRoutes = %+v, хочу %+v", in, wantIn)
	}
}
