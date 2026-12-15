package macproxy

import (
	"fmt"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Учёт сетевых потоков движка (спека: docs/monitor-spec.md, разд. 4.1).
// Реестр живёт в памяти процесса-движка; API и `macproxy flows` читают снимок.
// Ошибки учёта трафик не затрагивают: обёртки только суммируют байты.

// Route — куда ушло соединение.
type Route string

const (
	RouteDirect Route = "direct"
	RouteTunnel Route = "tunnel"
)

const (
	// maxActiveFlows — защитный потолок активных потоков. При переполнении
	// вытесняем самые старые (переводим в recent как «закрытые»): реестр не
	// должен расти бесконечно, а вытеснение старых сохраняет свежую картину.
	maxActiveFlows = 1000
	// recentMax — кольцо закрытых потоков.
	recentMax = 200
	// recentTTL — сколько держать закрытые в кольце (чистка при снимке).
	recentTTL = 5 * time.Minute
)

// Flow — один поток (соединение). PID/App появляются в шаге 2 (lsof);
// SrcPort — исходный локальный порт клиента (tun2socks), по нему потом
// находится процесс; в JSON не отдаётся.
type Flow struct {
	ID        string
	PID       int
	App       string
	BundleDir string
	Domain    string
	Address   string // "142.250.186.78:443"
	Route     Route
	SrcPort   int
	StartedAt time.Time
	BytesUp   atomic.Uint64
	BytesDown atomic.Uint64
	closedAt  atomic.Int64 // unixnano, 0 — активен
}

// FlowView — копия потока для JSON-снимка (/api/flows).
type FlowView struct {
	ID        string     `json:"id"`
	PID       int        `json:"pid"`
	App       string     `json:"app"`
	IconURL   string     `json:"iconUrl,omitempty"` // появится в шаге 3 (/api/icon)
	Domain    string     `json:"domain"`
	Address   string     `json:"address"`
	Route     Route      `json:"route"`
	BytesUp   uint64     `json:"bytesUp"`
	BytesDown uint64     `json:"bytesDown"`
	StartedAt time.Time  `json:"startedAt"`
	ClosedAt  *time.Time `json:"closedAt,omitempty"` // только у recent

	// В JSON не отдаётся: SrcPort нужен снимку для lsof-резолвера (разд. 4.4),
	// BundleDir — для будущих иконок (разд. 4.5).
	SrcPort   int    `json:"-"`
	BundleDir string `json:"-"`
}

// Snapshot — снимок реестра. Mode/Coverage заполняет движок (tun → "tun"/"all").
type Snapshot struct {
	Mode        string     `json:"mode"`
	Coverage    string     `json:"coverage"`
	GeneratedAt time.Time  `json:"generatedAt"`
	Active      []FlowView `json:"active"`
	Recent      []FlowView `json:"recent"`
}

// FlowInfo — данные о потоке при регистрации.
type FlowInfo struct {
	PID       int
	App       string
	BundleDir string
	Domain    string
	Address   string
	Route     Route
	SrcPort   int
}

// FlowRegistry — потокобезопасный реестр: активные + кольцо закрытых.
type FlowRegistry struct {
	mu     sync.Mutex
	active map[string]*Flow
	recent []*Flow // закрытые, от старых к свежим, ≤ recentMax
	seq    atomic.Uint64
}

func newFlowRegistry() *FlowRegistry {
	return &FlowRegistry{active: map[string]*Flow{}}
}

// newID — уникальный id вида "<unixnano>-<seq>" (монотонный атомарный счётчик).
func (r *FlowRegistry) newID() string {
	return fmt.Sprintf("%d-%d", time.Now().UnixNano(), r.seq.Add(1))
}

// Start — регистрирует поток и возвращает хендл для закрытия/обёрток.
func (r *FlowRegistry) Start(info FlowInfo) *FlowHandle {
	f := &Flow{
		ID:        r.newID(),
		PID:       info.PID,
		App:       info.App,
		BundleDir: info.BundleDir,
		Domain:    info.Domain,
		Address:   info.Address,
		Route:     info.Route,
		SrcPort:   info.SrcPort,
		StartedAt: time.Now(),
	}
	r.mu.Lock()
	for len(r.active) >= maxActiveFlows {
		oldest := r.oldestActiveLocked()
		if oldest == nil {
			break
		}
		r.closeLocked(oldest) // вытеснение: потолок активных (см. maxActiveFlows)
	}
	r.active[f.ID] = f
	r.mu.Unlock()
	return &FlowHandle{r: r, f: f}
}

// oldestActiveLocked — самый старый активный (StartedAt asc, при равенстве ID asc).
func (r *FlowRegistry) oldestActiveLocked() *Flow {
	var oldest *Flow
	for _, f := range r.active {
		if oldest == nil || f.StartedAt.Before(oldest.StartedAt) ||
			(f.StartedAt.Equal(oldest.StartedAt) && f.ID < oldest.ID) {
			oldest = f
		}
	}
	return oldest
}

// close — закрывает поток: помечает closedAt и переводит в кольцо recent.
// Идемпотентно (повторный вызов — no-op).
func (r *FlowRegistry) close(f *Flow) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeLocked(f)
}

func (r *FlowRegistry) closeLocked(f *Flow) {
	if f.closedAt.Load() != 0 {
		return
	}
	f.closedAt.Store(time.Now().UnixNano())
	if _, ok := r.active[f.ID]; ok {
		delete(r.active, f.ID)
		r.recent = append(r.recent, f)
		if n := len(r.recent) - recentMax; n > 0 {
			r.recent = r.recent[n:]
		}
	}
}

// Snapshot — снимок копиями (без гонок): активные новыми сверху,
// закрытые — чистятся по TTL. Mode/Coverage оставлены движку.
func (r *FlowRegistry) Snapshot() Snapshot {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()

	// чистка recent по TTL
	kept := r.recent[:0]
	for _, f := range r.recent {
		if now.Sub(time.Unix(0, f.closedAt.Load())) < recentTTL {
			kept = append(kept, f)
		}
	}
	r.recent = kept

	active := make([]*Flow, 0, len(r.active))
	for _, f := range r.active {
		active = append(active, f)
	}
	// новые сверху: StartedAt desc, при равенстве ID desc
	sort.Slice(active, func(i, j int) bool {
		a, b := active[i], active[j]
		if !a.StartedAt.Equal(b.StartedAt) {
			return a.StartedAt.After(b.StartedAt)
		}
		return a.ID > b.ID
	})
	views := make([]FlowView, 0, len(active))
	for _, f := range active {
		views = append(views, flowView(f))
	}
	closed := make([]FlowView, 0, len(r.recent))
	for _, f := range r.recent {
		closed = append(closed, closedView(f))
	}
	return Snapshot{GeneratedAt: now, Active: views, Recent: closed}
}

func flowView(f *Flow) FlowView {
	return FlowView{
		ID:        f.ID,
		PID:       f.PID,
		App:       f.App,
		Domain:    f.Domain,
		Address:   f.Address,
		Route:     f.Route,
		BytesUp:   f.BytesUp.Load(),
		BytesDown: f.BytesDown.Load(),
		StartedAt: f.StartedAt,
		SrcPort:   f.SrcPort,
		BundleDir: f.BundleDir,
	}
}

func closedView(f *Flow) FlowView {
	v := flowView(f)
	t := time.Unix(0, f.closedAt.Load())
	v.ClosedAt = &t
	return v
}

// startConn — регистрирует поток и оборачивает net.Conn счётчиками.
// Хелпер для splitProxy.
func (r *FlowRegistry) startConn(info FlowInfo, c net.Conn) net.Conn {
	return r.Start(info).WrapConn(c)
}

// startPacketConn — то же для UDP (net.PacketConn).
func (r *FlowRegistry) startPacketConn(info FlowInfo, pc net.PacketConn) net.PacketConn {
	return r.Start(info).WrapPacketConn(pc)
}

// FlowHandle — хендл живого потока: закрывает и оборачивает соединения.
type FlowHandle struct {
	r *FlowRegistry
	f *Flow
}

// Close — идемпотентно закрывает поток (активный → recent).
func (h *FlowHandle) Close() {
	h.r.close(h.f)
}

// WrapConn — net.Conn со счётчиками: Write → BytesUp, Read → BytesDown;
// Close закрывает и соединение, и поток (один раз).
func (h *FlowHandle) WrapConn(c net.Conn) net.Conn {
	return &countingConn{Conn: c, h: h}
}

// WrapPacketConn — то же для UDP: WriteTo → BytesUp, ReadFrom → BytesDown.
func (h *FlowHandle) WrapPacketConn(pc net.PacketConn) net.PacketConn {
	return &countingPacketConn{PacketConn: pc, h: h}
}

// countingConn — обёртка net.Conn со счётчиками байт.
type countingConn struct {
	net.Conn
	h    *FlowHandle
	once sync.Once
}

func (c *countingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if n > 0 {
		c.h.f.BytesUp.Add(uint64(n))
	}
	return n, err
}

func (c *countingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.h.f.BytesDown.Add(uint64(n))
	}
	return n, err
}

func (c *countingConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.Conn.Close()
		c.h.Close()
	})
	return err
}

// countingPacketConn — обёртка net.PacketConn со счётчиками байт.
type countingPacketConn struct {
	net.PacketConn
	h    *FlowHandle
	once sync.Once
}

func (c *countingPacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(b, addr)
	if n > 0 {
		c.h.f.BytesUp.Add(uint64(n))
	}
	return n, err
}

func (c *countingPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(b)
	if n > 0 {
		c.h.f.BytesDown.Add(uint64(n))
	}
	return n, addr, err
}

func (c *countingPacketConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.PacketConn.Close()
		c.h.Close()
	})
	return err
}
