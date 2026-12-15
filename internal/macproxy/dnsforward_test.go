package macproxy

import (
	"context"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestParseGetDNS(t *testing.T) {
	if got := parseGetDNS("There aren't any DNS Servers set on Wi-Fi.\n"); len(got) != 0 {
		t.Fatalf("parseGetDNS(не заданы) = %v, хочу пусто", got)
	}
	got := parseGetDNS("1.1.1.1\n8.8.8.8\n")
	if want := []string{"1.1.1.1", "8.8.8.8"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("parseGetDNS = %v, хочу %v", got, want)
	}
}

func TestParseScutilDNS(t *testing.T) {
	out := `DNS configuration

resolver #1
  nameserver[0] : 192.168.3.1
  if_index : 14 (en0)
  flags    : Request A records
  reach    : 0x00000002 (Reachable)

resolver #2
  domain   : local
  options  : mdns
  nameserver[0] : 224.0.0.251
`
	if got := parseScutilDNS(out); !reflect.DeepEqual(got, []string{"192.168.3.1"}) {
		t.Fatalf("parseScutilDNS = %v, хочу [192.168.3.1]", got)
	}
	// наш собственный адрес и loopback не должны попасть в прямые резолверы (петля)
	out = "resolver #1\n  nameserver[0] : 198.18.0.1\n  nameserver[1] : 127.0.0.1\n  nameserver[2] : 77.88.8.8\n"
	if got := parseScutilDNS(out); !reflect.DeepEqual(got, []string{"77.88.8.8"}) {
		t.Fatalf("parseScutilDNS(фильтр) = %v, хочу [77.88.8.8]", got)
	}
}

func TestParseDHCPDNS(t *testing.T) {
	out := "op = BOOTREPLY\ndomain_name_server (ip_mult): {192.168.3.1, 77.88.8.8}\n"
	if got := parseDHCPDNS(out); !reflect.DeepEqual(got, []string{"192.168.3.1", "77.88.8.8"}) {
		t.Fatalf("parseDHCPDNS = %v, хочу [192.168.3.1 77.88.8.8]", got)
	}
	if got := parseDHCPDNS("op = BOOTREPLY\n"); len(got) != 0 {
		t.Fatalf("parseDHCPDNS(без DNS) = %v, хочу пусто", got)
	}
}

func TestDirectResolverChain(t *testing.T) {
	// chain: orig-список (с дублями/loopback) + fallback всегда в конце.
	// dhcpResolvers зависит от системы, поэтому проверяем хвост и отсутствие дублей.
	got := directResolverChain([]string{"192.168.3.1", "192.168.3.1", "127.0.0.1", "198.18.0.1"}, "nonexistent0")
	want := []string{"192.168.3.1", fallbackRUdns}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("directResolverChain = %v, хочу %v", got, want)
	}
}

// TestLookupDomain — кэш «IP → домен»: запись из A/AAAA-ответов, нормализация,
// TTL-границы, дефолт при отсутствии TTL, истечение.
func TestLookupDomain(t *testing.T) {
	cfg := DefaultConfig()
	f := newDNSForwarder(cfg, newDirectIPTable(), []string{"192.168.3.1"})
	f.queryTunnel = func(req *dns.Msg, server string) (*dns.Msg, error) {
		resp := new(dns.Msg)
		resp.SetReply(req)
		resp.Answer = []dns.RR{
			&dns.A{
				Hdr: dns.RR_Header{Name: "WWW.Example.COM.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 30},
				A:   net.ParseIP("93.184.216.34"),
			},
			&dns.AAAA{
				Hdr:  dns.RR_Header{Name: "www.example.com.", Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: 0}, // без TTL → дефолт 300с
				AAAA: net.ParseIP("2606:2800:220:1:248:1893:25c8:1946"),
			},
		}
		return resp, nil
	}

	req := new(dns.Msg)
	req.SetQuestion("WWW.Example.COM.", dns.TypeA)
	f.resolve(req)
	// нормализация: lowercase, без точки; до DNS-ответа — пусто
	if got := f.LookupDomain("93.184.216.34"); got != "www.example.com" {
		t.Fatalf("LookupDomain = %q, хочу www.example.com", got)
	}
	if got := f.LookupDomain("2606:2800:220:1:248:1893:25c8:1946"); got != "www.example.com" {
		t.Fatalf("LookupDomain(AAAA) = %q, хочу www.example.com", got)
	}
	if got := f.LookupDomain("8.8.8.8"); got != "" {
		t.Fatalf("неизвестный IP: %q, хочу пусто", got)
	}

	// TTL 30с клампится в минимум 10с (30 > 10 — без изменений), проверим дефолт для Ttl=0
	f.mu.Lock()
	expAAAA := f.domains["2606:2800:220:1:248:1893:25c8:1946"].expiry
	f.mu.Unlock()
	if d := time.Until(expAAAA); d < 295*time.Second || d > 300*time.Second {
		t.Fatalf("TTL без значения = %v, хочу ~300s", d)
	}

	// истёкшая запись → пусто
	f.mu.Lock()
	e := f.domains["93.184.216.34"]
	e.expiry = time.Now().Add(-time.Second)
	f.domains["93.184.216.34"] = e
	f.mu.Unlock()
	if got := f.LookupDomain("93.184.216.34"); got != "" {
		t.Fatalf("истёкший домен: %q, хочу пусто", got)
	}
}

// TestLearnDomainsTTLClamp — границы TTL кэша доменов (10с … 24ч).
func TestLearnDomainsTTLClamp(t *testing.T) {
	cfg := DefaultConfig()
	f := newDNSForwarder(cfg, newDirectIPTable(), []string{"192.168.3.1"})
	f.queryTunnel = func(req *dns.Msg, _ string) (*dns.Msg, error) {
		resp := new(dns.Msg)
		resp.SetReply(req)
		resp.Answer = []dns.RR{
			&dns.A{Hdr: dns.RR_Header{Name: "tiny.example.com.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 1}, A: net.ParseIP("1.1.1.1")},
			&dns.A{Hdr: dns.RR_Header{Name: "huge.example.com.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 200000}, A: net.ParseIP("2.2.2.2")},
		}
		return resp, nil
	}
	req := new(dns.Msg)
	req.SetQuestion("tiny.example.com.", dns.TypeA)
	f.resolve(req)
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := time.Until(f.domains["1.1.1.1"].expiry); d < domainTTLMin-time.Second || d > domainTTLMin+time.Second {
		t.Fatalf("TTL 1с не поднят до минимума: %v", d)
	}
	if d := time.Until(f.domains["2.2.2.2"].expiry); d < domainTTLMax-time.Minute || d > domainTTLMax+time.Minute {
		t.Fatalf("TTL 200000с не срезан до максимума: %v", d)
	}
}

func TestMinMsgTTL(t *testing.T) {
	m := new(dns.Msg)
	m.Answer = []dns.RR{
		&dns.A{Hdr: dns.RR_Header{Ttl: 300}, A: net.ParseIP("1.2.3.4")},
		&dns.A{Hdr: dns.RR_Header{Ttl: 60}, A: net.ParseIP("5.6.7.8")},
	}
	if got := minMsgTTL(m); got != time.Minute {
		t.Fatalf("minMsgTTL = %v, хочу 1m", got)
	}
	if got := minMsgTTL(new(dns.Msg)); got != directTTLMin {
		t.Fatalf("minMsgTTL(пустой) = %v, хочу %v", got, directTTLMin)
	}
}

// TestForwarderSplitAndCache — ru идёт напрямую и попадает в direct-таблицу,
// остальное через туннель; повторный запрос берётся из кэша.
func TestForwarderSplitAndCache(t *testing.T) {
	cfg := DefaultConfig()
	table := newDirectIPTable()
	f := newDNSForwarder(cfg, table, []string{"192.168.3.1"})

	var nDirect, nTunnel int
	answer := func(req *dns.Msg, ip string) *dns.Msg {
		resp := new(dns.Msg)
		resp.SetReply(req)
		resp.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300},
			A:   net.ParseIP(ip),
		}}
		return resp
	}
	f.queryDirect = func(_ context.Context, req *dns.Msg, server string) (*dns.Msg, error) {
		nDirect++
		if server != "192.168.3.1" {
			t.Fatalf("прямой запрос ушёл не туда: %s", server)
		}
		return answer(req, "5.255.255.77"), nil
	}
	f.queryTunnel = func(req *dns.Msg, server string) (*dns.Msg, error) {
		nTunnel++
		return answer(req, "142.250.185.14"), nil
	}

	req := new(dns.Msg)
	req.SetQuestion("ya.ru.", dns.TypeA)
	req.Id = 1234
	resp := f.resolve(req)
	if nDirect != 1 || nTunnel != 0 {
		t.Fatalf("ya.ru: direct=%d tunnel=%d, хочу 1/0", nDirect, nTunnel)
	}
	if resp.Id != 1234 || len(resp.Answer) != 1 {
		t.Fatalf("ответ: id=%d answers=%d", resp.Id, len(resp.Answer))
	}
	if !table.has("5.255.255.77") {
		t.Fatal("IP прямого ответа не попал в direct-таблицу")
	}

	// повтор — из кэша, с новым Id
	req2 := req.Copy()
	req2.Id = 4321
	resp2 := f.resolve(req2)
	if nDirect != 1 {
		t.Fatalf("повторный ya.ru: direct=%d, хочу 1 (кэш)", nDirect)
	}
	if resp2.Id != 4321 {
		t.Fatalf("кэш не переписал Id: %d", resp2.Id)
	}

	req3 := new(dns.Msg)
	req3.SetQuestion("youtube.com.", dns.TypeA)
	f.resolve(req3)
	if nTunnel != 1 {
		t.Fatalf("youtube.com: tunnel=%d, хочу 1", nTunnel)
	}
	if table.has("142.250.185.14") {
		t.Fatal("туннельный IP не должен попадать в direct-таблицу")
	}
}
