package macproxy

import (
	"context"
	"net"
	"net/netip"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/xjasonlyu/tun2socks/v2/metadata"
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

// TestDialContextFlowRegistration — успешный dial регистрирует поток (route по
// решению, адрес и порт клиента из метаданных), неудавшийся — не регистрирует.
func TestDialContextFlowRegistration(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)

	table := newDirectIPTable()
	reg := newFlowRegistry()
	p := &splitProxy{direct: table, flows: reg}

	md := &metadata.Metadata{
		Network: metadata.TCP,
		SrcIP:   netip.MustParseAddr("198.18.0.2"),
		DstIP:   netip.MustParseAddr("127.0.0.1"),
		SrcPort: 51234,
		DstPort: port,
	}
	conn, err := p.DialContext(context.Background(), md)
	if err != nil {
		t.Fatal(err)
	}
	snap := reg.Snapshot()
	if len(snap.Active) != 1 {
		t.Fatalf("активных потоков = %d, хочу 1", len(snap.Active))
	}
	f := snap.Active[0]
	if f.Address != "127.0.0.1:"+itoaPort(port) || f.Route != RouteDirect {
		t.Fatalf("поток: %+v", f)
	}
	reg.mu.Lock()
	srcPort := reg.active[f.ID].SrcPort
	reg.mu.Unlock()
	if srcPort != 51234 {
		t.Fatalf("порт клиента = %d, хочу 51234", srcPort)
	}
	// закрытие соединения — поток уходит в recent
	_ = conn.Close()
	if snap := reg.Snapshot(); len(snap.Active) != 0 || len(snap.Recent) != 1 {
		t.Fatalf("после Close: active=%d recent=%d, хочу 0/1", len(snap.Active), len(snap.Recent))
	}

	// dial в закрытый порт — ошибки, потока нет
	md.DstPort = 1
	if _, err := p.DialContext(context.Background(), md); err == nil {
		t.Fatal("ожидалась ошибка dial")
	}
	if snap := reg.Snapshot(); len(snap.Active) != 0 || len(snap.Recent) != 1 {
		t.Fatalf("после ошибочного dial: active=%d recent=%d, хочу 0/1", len(snap.Active), len(snap.Recent))
	}
}

// TestDialUDPFlowRegistration — direct-UDP учитываем, DNS:53 и дропнутый
// не-direct UDP — нет.
func TestDialUDPFlowRegistration(t *testing.T) {
	cfg := DefaultConfig()
	table := newDirectIPTable()
	reg := newFlowRegistry()
	p := &splitProxy{direct: table, flows: reg, fwd: newDNSForwarder(cfg, table, []string{"192.168.3.1"})}

	// DNS-поток в локальный форвардер — не регистрируем
	md := &metadata.Metadata{
		Network: metadata.UDP,
		DstIP:   netip.MustParseAddr("8.8.8.8"),
		DstPort: 53,
		SrcPort: 40000,
	}
	pc, err := p.DialUDP(md)
	if err != nil {
		t.Fatal(err)
	}
	_ = pc.Close()
	if snap := reg.Snapshot(); len(snap.Active) != 0 {
		t.Fatalf("DNS-поток не должен регистрироваться: active=%d", len(snap.Active))
	}

	// не-direct UDP дропается — не регистрируем
	md = &metadata.Metadata{Network: metadata.UDP, DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 443, SrcPort: 40000}
	if _, err := p.DialUDP(md); err == nil {
		t.Fatal("ожидалась ошибка дропа не-direct UDP")
	}
	if snap := reg.Snapshot(); len(snap.Active) != 0 {
		t.Fatalf("дропнутый UDP не должен регистрироваться: active=%d", len(snap.Active))
	}

	// direct-UDP (loopback) — регистрируем с маршрутом direct
	md = &metadata.Metadata{Network: metadata.UDP, DstIP: netip.MustParseAddr("127.0.0.1"), DstPort: 5353, SrcPort: 40001}
	pc, err = p.DialUDP(md)
	if err != nil {
		t.Fatal(err)
	}
	snap := reg.Snapshot()
	if len(snap.Active) != 1 {
		t.Fatalf("active=%d, хочу 1", len(snap.Active))
	}
	f := snap.Active[0]
	if f.Address != "127.0.0.1:5353" || f.Route != RouteDirect {
		t.Fatalf("UDP-поток: %+v", f)
	}
	reg.mu.Lock()
	srcPort := reg.active[f.ID].SrcPort
	reg.mu.Unlock()
	if srcPort != 40001 {
		t.Fatalf("порт клиента = %d, хочу 40001", srcPort)
	}
	_ = pc.Close()
	if snap := reg.Snapshot(); len(snap.Active) != 0 || len(snap.Recent) != 1 {
		t.Fatalf("после Close: active=%d recent=%d, хочу 0/1", len(snap.Active), len(snap.Recent))
	}
}

func itoaPort(port uint16) string {
	return strconv.Itoa(int(port))
}
