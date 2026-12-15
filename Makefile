.PHONY: build build-universal frontend test test-go test-web vet clean

# ---------- фронтенд (спека: docs/monitor-spec.md, разд. 7) ----------

# Сборка фронтенда мониторинга: web/ → internal/macproxy/webui/dist.
# Требуется Node 20+ (vite 7 / vitest 4). Зависимости ставятся один раз —
# по наличию web/node_modules; локфайл создавали через npm@12, поэтому
# ставим через `npm ci` (на npm 10 локальный `npm install` падал с ошибкой
# arborist — оставляем его как fallback).
frontend:
	@command -v node >/dev/null 2>&1 || { \
		echo "✗ node не найден: сборка фронтенда требует Node 20+ (https://nodejs.org)"; \
		echo "  node is required to build the frontend (Node 20+)"; \
		exit 1; \
	}
	@node_major=$$(node -p 'process.versions.node.split(".")[0]'); \
	if [ "$$node_major" -lt 20 ]; then \
		echo "✗ нужен Node 20+, найден $$(node --version) (Node 20+ required)"; \
		exit 1; \
	fi
	@cd web && { \
		if [ ! -d node_modules ]; then \
			echo "▸ установка зависимостей фронтенда (npm ci)..."; \
			npm ci || npm install || { \
				echo "✗ не удалось установить зависимости фронтенда (failed to install web dependencies)"; \
				exit 1; \
			}; \
		fi; \
		npm run build; \
	}

# ---------- сборка ----------

# собирает бинарь под текущую архитектуру; фронтенд собирается автоматически
build: frontend
	go build -o macproxy ./cmd/macproxy

# универсальный бинарь (arm64 + amd64) — для раздачи в GitHub Releases.
# Кросс-сборка возможна, потому что код чистый Go (lsof/sips — exec, без cgo);
# CGO_ENABLED=0 закрепляет это.
build-universal: frontend
	mkdir -p dist
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o dist/macproxy-darwin-arm64 ./cmd/macproxy
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -o dist/macproxy-darwin-amd64 ./cmd/macproxy
	lipo -create -output dist/macproxy dist/macproxy-darwin-arm64 dist/macproxy-darwin-amd64
	@echo "dist/macproxy — universal binary"

# ---------- тесты ----------

test: test-go test-web

test-go:
	go test ./...

# фронтовые тесты (vitest, jsdom); собранный dist не требуется.
# Без node/npm — понятное сообщение и пропуск (Go-тесты не зависят от Node).
test-web:
	@if ! command -v npm >/dev/null 2>&1; then \
		echo "⚠ node/npm не найдены — фронтовые тесты пропущены (web tests skipped: Node.js not found)"; \
	else \
		cd web && { \
			if [ ! -d node_modules ]; then \
				echo "▸ установка зависимостей фронтенда (npm ci)..."; \
				npm ci || npm install; \
			fi; \
			npm test; \
		}; \
	fi

# ---------- прочее ----------

vet:
	go vet ./...

clean:
	rm -rf macproxy dist
