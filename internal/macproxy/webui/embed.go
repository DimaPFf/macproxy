// Package webui — встроенная статика фронтенда мониторинга (спека:
// docs/monitor-spec.md, разд. 5, 7). Исходники в web/, сборка Vite кладёт
// результат в dist/ (в репозитории лежит закоммиченный placeholder, чтобы
// `go build ./...` работал без npm; `npm run build` перезаписывает его).
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// dist — содержимое каталога dist (index.html + assets/).
var dist = func() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		// невозможно: путь-константа всегда есть в embed.FS
		panic("webui: " + err.Error())
	}
	return sub
}()

// fileServer отдаёт существующие файлы (и выставляет Content-Type).
var fileServer = http.FileServerFS(dist)

// Handler — раздача статики: существующие файлы отдаёт http.FileServerFS,
// неизвестные пути — index.html (SPA fallback), каталоги наружу не отдаём.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "."
		}
		info, err := fs.Stat(dist, p)
		switch {
		case err != nil:
			// файла нет — SPA-роут (сейчас их нет) получает index.html
			r.URL.Path = "/"
		case info.IsDir() && p != ".":
			http.NotFound(w, r) // листинги каталогов наружу не отдаём
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}
