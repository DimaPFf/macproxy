package macproxy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// vpnState — состояние VPN-режима: ~/.macproxy/vpn-state.json.
// Нужно для восстановления после краха/перезагрузки и для идемпотентных vpn on/off.
type vpnState struct {
	Active      bool      `json:"active"`
	Service     string    `json:"service"`
	Gateway     string    `json:"gateway"`
	Iface       string    `json:"iface"`
	OrigDNS     []string  `json:"orig_dns"` // исходный системный DNS (пусто = DHCP/Empty)
	DirectHosts []string  `json:"direct_hosts,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func vpnStatePath(dir string) string { return filepath.Join(dir, "vpn-state.json") }

// loadVPNState читает state; (nil, nil) если файла нет.
func loadVPNState(dir string) (*vpnState, error) {
	b, err := os.ReadFile(vpnStatePath(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var st vpnState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// saveVPNState пишет state атомарно (tmp + rename).
func saveVPNState(dir string, st *vpnState) error {
	if st != nil {
		st.UpdatedAt = time.Now()
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := vpnStatePath(dir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// vpnActive — активен ли VPN-режим по state (для install/status).
func vpnActive(dir string) bool {
	st, err := loadVPNState(dir)
	return err == nil && st != nil && st.Active
}
