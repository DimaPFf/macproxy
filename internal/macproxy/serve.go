package macproxy

import (
	"fmt"
	"log"
	"net/http"
	"path/filepath"
)

// Serve — раздаёт proxy.pac по HTTP и поднимает HTTP-прокси → SOCKS5 (один LaunchAgent).
// Падение любого listener'а завершает процесс — launchd (KeepAlive) перезапустит.
func Serve(cfg *Config) error {
	errc := make(chan error, 2)
	go func() { errc <- servePAC(cfg) }()
	go func() { errc <- serveHTTPProxy(cfg) }()
	return <-errc
}

// servePAC — раздаёт сгенерированный proxy.pac по HTTP (замена python http.server).
func servePAC(cfg *Config) error {
	pacPath := filepath.Join(cfg.Dir, "proxy.pac")
	mux := http.NewServeMux()
	mux.HandleFunc("/proxy.pac", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ns-proxy-autoconfig")
		http.ServeFile(w, r, pacPath)
	})
	addr := fmt.Sprintf("127.0.0.1:%d", cfg.PACPort)
	log.Printf("macproxy serve: %s → http://%s/proxy.pac", pacPath, addr)
	return http.ListenAndServe(addr, mux)
}
