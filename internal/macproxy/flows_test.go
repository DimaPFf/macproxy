package macproxy

import (
	"net"
	"sync"
	"testing"
	"time"
)

// fakeConn — минимальный net.Conn: считает байты, без сокетов.
type fakeConn struct {
	closed int
	mu     sync.Mutex
}

func (c *fakeConn) Read(b []byte) (int, error)         { return len(b), nil }
func (c *fakeConn) Write(b []byte) (int, error)        { return len(b), nil }
func (c *fakeConn) Close() error                       { c.mu.Lock(); c.closed++; c.mu.Unlock(); return nil }
func (c *fakeConn) LocalAddr() net.Addr                { return nil }
func (c *fakeConn) RemoteAddr() net.Addr               { return nil }
func (c *fakeConn) SetDeadline(t time.Time) error      { return nil }
func (c *fakeConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *fakeConn) SetWriteDeadline(t time.Time) error { return nil }

// fakePacketConn — минимальный net.PacketConn.
type fakePacketConn struct {
	closed int
	mu     sync.Mutex
}

func (c *fakePacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	return len(b), nil, nil
}
func (c *fakePacketConn) WriteTo(b []byte, addr net.Addr) (int, error) { return len(b), nil }
func (c *fakePacketConn) Close() error                                 { c.mu.Lock(); c.closed++; c.mu.Unlock(); return nil }
func (c *fakePacketConn) LocalAddr() net.Addr                          { return nil }
func (c *fakePacketConn) SetDeadline(t time.Time) error                { return nil }
func (c *fakePacketConn) SetReadDeadline(t time.Time) error            { return nil }
func (c *fakePacketConn) SetWriteDeadline(t time.Time) error           { return nil }

func TestCountingConn(t *testing.T) {
	reg := newFlowRegistry()
	fc := &fakeConn{}
	h := reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteDirect})
	c := h.WrapConn(fc)

	buf := make([]byte, 100)
	if _, err := c.Write(buf[:40]); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(buf[:80]); err != nil {
		t.Fatal(err)
	}
	snap := reg.Snapshot()
	if len(snap.Active) != 1 || snap.Active[0].BytesUp != 40 || snap.Active[0].BytesDown != 80 {
		t.Fatalf("счётчики: up=%d down=%d, хочу 40/80", snap.Active[0].BytesUp, snap.Active[0].BytesDown)
	}
	if snap.Active[0].ClosedAt != nil {
		t.Fatal("активный поток не должен иметь closedAt")
	}

	// идемпотентный Close: соединение и поток закрываются один раз
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	fc.mu.Lock()
	closed := fc.closed
	fc.mu.Unlock()
	if closed != 1 {
		t.Fatalf("underlying Close вызван %d раз, хочу 1", closed)
	}
	snap = reg.Snapshot()
	if len(snap.Active) != 0 || len(snap.Recent) != 1 {
		t.Fatalf("после Close: active=%d recent=%d, хочу 0/1", len(snap.Active), len(snap.Recent))
	}
	if snap.Recent[0].ClosedAt == nil || snap.Recent[0].BytesUp != 40 || snap.Recent[0].BytesDown != 80 {
		t.Fatalf("recent-поток: bytes=%d/%d closedAt=%v", snap.Recent[0].BytesUp, snap.Recent[0].BytesDown, snap.Recent[0].ClosedAt)
	}
	// повторное Close хендла — no-op
	h.Close()
	if snap := reg.Snapshot(); len(snap.Recent) != 1 {
		t.Fatalf("повторный Close хендла задублировал recent: %d", len(snap.Recent))
	}
}

func TestCountingPacketConn(t *testing.T) {
	reg := newFlowRegistry()
	fc := &fakePacketConn{}
	h := reg.Start(FlowInfo{Address: "1.2.3.4:53", Route: RouteDirect})
	c := h.WrapPacketConn(fc)

	buf := make([]byte, 64)
	if n, err := c.WriteTo(buf[:30], nil); err != nil || n != 30 {
		t.Fatalf("WriteTo = %d, %v", n, err)
	}
	if n, _, err := c.ReadFrom(buf[:50]); err != nil || n != 50 {
		t.Fatalf("ReadFrom = %d, %v", n, err)
	}
	snap := reg.Snapshot()
	if len(snap.Active) != 1 || snap.Active[0].BytesUp != 30 || snap.Active[0].BytesDown != 50 {
		t.Fatalf("счётчики: up=%d down=%d, хочу 30/50", snap.Active[0].BytesUp, snap.Active[0].BytesDown)
	}
	_ = c.Close()
	_ = c.Close()
	fc.mu.Lock()
	closed := fc.closed
	fc.mu.Unlock()
	if closed != 1 {
		t.Fatalf("underlying Close вызван %d раз, хочу 1", closed)
	}
	if snap := reg.Snapshot(); len(snap.Active) != 0 || len(snap.Recent) != 1 {
		t.Fatalf("после Close: active=%d recent=%d, хочу 0/1", len(snap.Active), len(snap.Recent))
	}
}

func TestFlowRegistryLifecycleAndSorting(t *testing.T) {
	reg := newFlowRegistry()
	h1 := reg.Start(FlowInfo{Address: "1.1.1.1:443", Route: RouteTunnel})
	h2 := reg.Start(FlowInfo{Address: "2.2.2.2:80", Route: RouteDirect})
	h3 := reg.Start(FlowInfo{Address: "3.3.3.3:443", Route: RouteTunnel})

	// подстраиваем время старта: h1 старше всех, h2 и h3 — ровно одновременно
	// (тай-брейк по ID desc)
	t0 := time.Now()
	reg.mu.Lock()
	reg.active[h1.f.ID].StartedAt = t0.Add(-time.Hour)
	reg.active[h2.f.ID].StartedAt = t0
	reg.active[h3.f.ID].StartedAt = t0
	reg.mu.Unlock()

	snap := reg.Snapshot()
	if len(snap.Active) != 3 {
		t.Fatalf("active=%d, хочу 3", len(snap.Active))
	}
	if snap.Active[2].Address != "1.1.1.1:443" {
		t.Fatalf("последним должен быть самый старый: %s", snap.Active[2].Address)
	}
	// h2/h3 стартовали в один момент — наверху больший ID
	if snap.Active[0].ID <= snap.Active[1].ID {
		t.Fatalf("при равном StartedAt ID должен убывать: %s !> %s", snap.Active[0].ID, snap.Active[1].ID)
	}
	if snap.GeneratedAt.IsZero() {
		t.Fatal("generatedAt пуст")
	}

	// закрытие — активный уходит в recent, активные копии не мутируются
	h2.Close()
	snap = reg.Snapshot()
	if len(snap.Active) != 2 || len(snap.Recent) != 1 {
		t.Fatalf("после h2.Close: active=%d recent=%d, хочу 2/1", len(snap.Active), len(snap.Recent))
	}
	if snap.Recent[0].Address != "2.2.2.2:80" || snap.Recent[0].ClosedAt == nil {
		t.Fatalf("recent: %+v", snap.Recent[0])
	}
	h1.Close()
	h3.Close()
	snap = reg.Snapshot()
	if len(snap.Active) != 0 {
		t.Fatalf("все закрыты, а active=%d", len(snap.Active))
	}
}

func TestFlowRegistrySnapshotCopies(t *testing.T) {
	reg := newFlowRegistry()
	h := reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteDirect})
	snap := reg.Snapshot()
	snap.Active[0].Address = "изменено"
	snap.Active[0].BytesUp = 999
	snap2 := reg.Snapshot()
	if snap2.Active[0].Address != "1.2.3.4:443" || snap2.Active[0].BytesUp != 0 {
		t.Fatalf("снимок не копия: %+v", snap2.Active[0])
	}
	h.Close()
}

func TestFlowRegistryRecentCapAndTTL(t *testing.T) {
	reg := newFlowRegistry()
	for i := 0; i < recentMax+10; i++ {
		reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteDirect}).Close()
	}
	snap := reg.Snapshot()
	if len(snap.Recent) != recentMax {
		t.Fatalf("recent=%d, хочу %d (кольцо)", len(snap.Recent), recentMax)
	}

	// TTL: старые закрытые выметаются при снимке
	reg.mu.Lock()
	oldID := reg.recent[0].ID
	reg.recent[0].closedAt.Store(time.Now().Add(-recentTTL - time.Minute).UnixNano())
	reg.mu.Unlock()
	snap = reg.Snapshot()
	if len(snap.Recent) != recentMax-1 {
		t.Fatalf("recent=%d, хочу %d (TTL-чистка)", len(snap.Recent), recentMax-1)
	}
	for _, f := range snap.Recent {
		if f.ID == oldID {
			t.Fatal("истёкший поток остался в recent")
		}
	}
}

func TestFlowRegistryActiveCap(t *testing.T) {
	reg := newFlowRegistry()
	var firstID string
	for i := 0; i < maxActiveFlows+1; i++ {
		h := reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteDirect})
		if i == 0 {
			firstID = h.f.ID
		} // держим все открытыми: на 1001-м вытеснится самый старый
	}
	snap := reg.Snapshot()
	if len(snap.Active) != maxActiveFlows {
		t.Fatalf("active=%d, хочу потолок %d", len(snap.Active), maxActiveFlows)
	}
	if len(snap.Recent) != 1 || snap.Recent[0].ID != firstID {
		t.Fatalf("при переполнении самый старый должен уйти в recent, recent=%d", len(snap.Recent))
	}
}

func TestFlowRegistryIDFormat(t *testing.T) {
	reg := newFlowRegistry()
	h1 := reg.Start(FlowInfo{})
	defer h1.Close()
	h2 := reg.Start(FlowInfo{})
	defer h2.Close()
	id := h1.f.ID
	if id == h2.f.ID {
		t.Fatalf("ID не уникальны: %s", id)
	}
	// формат "<unixnano>-<seq>"
	i := 0
	for i < len(id) && id[i] >= '0' && id[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(id) || id[i] != '-' {
		t.Fatalf("ID не в форме unixnano-seq: %s", id)
	}
}

func TestFlowRegistryConcurrent(t *testing.T) {
	reg := newFlowRegistry()
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				h := reg.Start(FlowInfo{Address: "1.2.3.4:443", Route: RouteDirect})
				buf := make([]byte, 32)
				_, _ = h.WrapConn(&fakeConn{}).Write(buf)
				_ = reg.Snapshot()
				h.Close()
			}
		}()
	}
	wg.Wait()
	if snap := reg.Snapshot(); len(snap.Active) != 0 {
		t.Fatalf("после гонки active=%d, хочу 0", len(snap.Active))
	}
}
