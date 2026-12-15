package macproxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Иконки приложений (спека: docs/monitor-spec.md, разд. 4.5, шаг 3).
// GET /api/icon?pid=<N>: PID → BundleDir (из lsof-резолвера) → CFBundleIconFile
// из Contents/Info.plist (через plutil) → конвертация icns в PNG (sips,
// fallback qlmanage) → кэш <cfg.Dir>/icons/<sha256(BundleDir)>.png.
// Любая ошибка — 404 и лог, мониторинг не роняет движок.

const (
	// iconCmdTimeout — таймаут внешних команд (plutil/sips/qlmanage).
	// qlmanage на машине без графической сессии может висеть — убиваем по таймауту.
	iconCmdTimeout = 5 * time.Second
	// iconCacheMaxAge — Cache-Control для отдачи кэшированного PNG.
	iconCacheMaxAge = 86400
)

// iconService — обработчик /api/icon. Внешние команды вынесены в поля:
// подменяются в тестах (реальный вызов в юнит-тестах не нужен).
type iconService struct {
	dir   string           // cfg.Dir (кэш — подкаталог icons)
	procs *ProcessResolver // PID → BundleDir (nil → иконок нет)

	// подменяемые внешние зависимости
	plutil func(plist string) ([]byte, error)          // JSON из Info.plist
	sips   func(icns, outPNG string) error             // конвертация icns → png
	qlman  func(bundle, outDir string) (string, error) // fallback: путь к PNG
}

func newIconService(dir string, procs *ProcessResolver) *iconService {
	return &iconService{
		dir:    dir,
		procs:  procs,
		plutil: plutilJSON,
		sips:   sipsConvertPNG,
		qlman:  qlmanagePNG,
	}
}

// handleIcon — GET /api/icon?pid=<N>&token=... → PNG (Content-Type image/png,
// Cache-Control public, max-age=86400). PID не число/отрицательный → 400;
// PID не найден, бандла нет, иконку собрать не удалось → 404.
func (s *iconService) handleIcon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	pid, err := strconv.Atoi(r.URL.Query().Get("pid"))
	if err != nil || pid < 0 {
		http.Error(w, "bad pid", http.StatusBadRequest)
		return
	}
	png, ok := s.pngForPID(pid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", fmt.Sprintf("public, max-age=%d", iconCacheMaxAge))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

// pngForPID — PNG-байты иконки процесса: кэш на диске или сборка с нуля.
func (s *iconService) pngForPID(pid int) ([]byte, bool) {
	if s.procs == nil {
		return nil, false
	}
	info := s.procs.LookupPID(pid)
	bundle := info.BundleDir
	if bundle == "" {
		return nil, false // не бандл (curl и т.п.) — буквенный аватар на фронте
	}
	if st, err := os.Stat(bundle); err != nil || !st.IsDir() {
		log.Printf("icons: бандл %q недоступен: %v", bundle, err)
		return nil, false
	}
	cachePath := filepath.Join(s.dir, "icons", bundleHash(bundle)+".png")
	if png, err := os.ReadFile(cachePath); err == nil && len(png) > 0 {
		return png, true // попадание в кэш — без plutil/sips
	}
	png, err := s.buildPNG(bundle, cachePath)
	if err != nil {
		log.Printf("icons: pid=%d (%s): %v", pid, bundle, err)
		return nil, false
	}
	return png, true
}

// buildPNG — собирает PNG из бандла и атомарно кладёт в кэш (tmp + rename).
func (s *iconService) buildPNG(bundle, cachePath string) ([]byte, error) {
	icns, err := s.findICNS(bundle)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "macproxy-icon")
	if err != nil {
		return nil, fmt.Errorf("временный каталог: %w", err)
	}
	defer os.RemoveAll(tmp)

	pngPath := filepath.Join(tmp, "icon.png")
	if err := s.sips(icns, pngPath); err != nil {
		log.Printf("icons: sips не смог (%v), пробуем qlmanage", err)
		fallback, ferr := s.qlman(bundle, tmp)
		if ferr != nil {
			return nil, fmt.Errorf("конвертация иконки: sips: %v; qlmanage: %v", err, ferr)
		}
		pngPath = fallback
	}

	png, err := os.ReadFile(pngPath)
	if err != nil {
		return nil, fmt.Errorf("чтение png: %w", err)
	}
	if len(png) == 0 {
		return nil, fmt.Errorf("конвертер дал пустой файл")
	}
	// атомарная запись в кэш: tmp-файл рядом с назначением + rename
	tmpCache := cachePath + ".tmp"
	if err := WriteFilePerm(tmpCache, png, 0o644); err != nil {
		log.Printf("icons: кэш не записан: %v", err) // не критично — отдаём без кэша
		return png, nil
	}
	if err := os.Rename(tmpCache, cachePath); err != nil {
		_ = os.Remove(tmpCache)
		log.Printf("icons: rename кэша: %v", err)
	}
	return png, nil
}

// findICNS — путь к .icns: CFBundleIconFile из Info.plist (plutil → JSON);
// без расширения добавляем .icns; не нашлось/файла нет — первый *.icns в
// Contents/Resources (включая подкаталоги на один уровень).
func (s *iconService) findICNS(bundle string) (string, error) {
	plist := filepath.Join(bundle, "Contents", "Info.plist")
	if data, err := s.plutil(plist); err != nil {
		log.Printf("icons: plutil %s: %v", plist, err)
	} else if name := bundleIconFileFromJSON(data); name != "" {
		p := filepath.Join(bundle, "Contents", "Resources", name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p := firstGlobICNS(bundle); p != "" {
		return p, nil
	}
	return "", fmt.Errorf("icns не найден в %s", bundle)
}

// bundleIconFileFromJSON — чистая функция: CFBundleIconFile из JSON Info.plist
// (выход plutil); без расширения добавляется .icns. Пусто — поле не задано.
func bundleIconFileFromJSON(data []byte) string {
	var plist struct {
		IconFile string `json:"CFBundleIconFile"`
	}
	if err := json.Unmarshal(data, &plist); err != nil {
		return ""
	}
	name := strings.TrimSpace(plist.IconFile)
	if name == "" {
		return ""
	}
	if filepath.Ext(name) == "" {
		name += ".icns"
	}
	return name
}

// firstGlobICNS — первый *.icns в Contents/Resources (и в подкаталогах
// на один уровень); порядок алфавитный для детерминированности.
func firstGlobICNS(bundle string) string {
	res := filepath.Join(bundle, "Contents", "Resources")
	for _, pattern := range []string{"*.icns", "*/*.icns"} {
		m, err := filepath.Glob(filepath.Join(res, pattern))
		if err != nil {
			continue
		}
		sort.Strings(m)
		if len(m) > 0 {
			return m[0]
		}
	}
	return ""
}

func bundleHash(bundle string) string {
	sum := sha256.Sum256([]byte(bundle))
	return hex.EncodeToString(sum[:])
}

// ---- внешние команды (exec, без shell, с таймаутом) ----

func plutilJSON(plist string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), iconCmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "plutil", "-convert", "json", "-o", "-", plist).Output()
	if err != nil {
		return nil, fmt.Errorf("plutil: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func sipsConvertPNG(icns, outPNG string) error {
	ctx, cancel := context.WithTimeout(context.Background(), iconCmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sips", "-s", "format", "png", icns, "--out", outPNG).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// qlmanagePNG — fallback-конвертация: миниатюра бандла (квадрат 64px).
// Известная особенность: без графической сессии может висеть — потому
// строго под контекстом с таймаутом.
func qlmanagePNG(bundle, outDir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), iconCmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "qlmanage", "-t", "-s", "64", "-o", outDir, bundle).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	p := filepath.Join(outDir, strings.TrimSuffix(filepath.Base(bundle), ".app")+".png")
	if st, err := os.Stat(p); err != nil || st.Size() == 0 {
		return "", fmt.Errorf("qlmanage не создал файл: %s", p)
	}
	return p, nil
}
