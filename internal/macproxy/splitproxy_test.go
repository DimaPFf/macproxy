package macproxy

import (
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestIsDirectDest(t *testing.T) {
	table := newDirectIPTable()
	table.add("5.255.255.77", time.Minute)
	table.add("5.255.255.78", time.Minute)
	p := &splitProxy{direct: table, routeOK: func(ip string) bool { return ip == "5.255.255.77" }}
	cases := []struct {
		ip   string
		want bool
	}{
		{"127.0.0.1", true},
		{"192.168.3.1", true},
		{"10.1.2.3", true},
		{"169.254.1.1", true},
		{"5.255.255.77", true},
		{"5.255.255.78", false}, // в таблице, но host-маршрута нет → в туннель, не в петлю
		{"142.250.185.14", false},
	}
	for _, c := range cases {
		if got := p.isDirectDest(netip.MustParseAddr(c.ip)); got != c.want {
			t.Fatalf("isDirectDest(%s) = %v, хочу %v", c.ip, got, c.want)
		}
	}
}

func TestDNSPacketConn(t *testing.T) {
	dst := &net.UDPAddr{IP: net.ParseIP("1.1.1.1"), Port: 53}
	resolve := func(req *dns.Msg) *dns.Msg {
		resp := new(dns.Msg)
		resp.SetReply(req)
		resp.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("93.184.216.34"),
		}}
		return resp
	}
	c := newDNSPacketConn(resolve, dst)
	defer c.Close()

	req := new(dns.Msg)
	req.SetQuestion("example.com.", dns.TypeA)
	packed, err := req.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.WriteTo(packed, dst); err != nil || n != len(packed) {
		t.Fatalf("WriteTo = %d, %v", n, err)
	}

	buf := make([]byte, 4096)
	if err := c.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	n, from, err := c.ReadFrom(buf)
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if from.String() != "1.1.1.1:53" {
		t.Fatalf("адрес ответа = %s, хочу 1.1.1.1:53 (symmetric NAT дропнет иначе)", from)
	}
	resp := new(dns.Msg)
	if err := resp.Unpack(buf[:n]); err != nil {
		t.Fatalf("ответ не распаковался: %v", err)
	}
	if len(resp.Answer) != 1 || resp.Id != req.Id {
		t.Fatalf("ответ: answers=%d id=%d", len(resp.Answer), resp.Id)
	}

	// истёкший дедлайн — таймаут (движок завершает сессию штатно)
	_ = c.SetReadDeadline(time.Now().Add(-time.Second))
	if _, _, err := c.ReadFrom(buf); err != os.ErrDeadlineExceeded {
		t.Fatalf("ReadFrom с истёкшим дедлайном = %v, хочу ErrDeadlineExceeded", err)
	}

	// закрытый конн — net.ErrClosed
	c.Close()
	if _, _, err := c.ReadFrom(buf); err != net.ErrClosed {
		t.Fatalf("ReadFrom после Close = %v, хочу ErrClosed", err)
	}
}
