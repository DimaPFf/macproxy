.PHONY: build build-universal test vet clean

# собирает бинарь под текущую архитектуру
build:
	go build -o macproxy ./cmd/macproxy

# универсальный бинарь (arm64 + amd64) — для раздачи в GitHub Releases
build-universal:
	mkdir -p dist
	go build -o dist/macproxy-darwin-arm64 ./cmd/macproxy
	go build -o dist/macproxy-darwin-amd64 ./cmd/macproxy
	lipo -create -output dist/macproxy dist/macproxy-darwin-arm64 dist/macproxy-darwin-amd64
	@echo "dist/macproxy — universal binary"

test:
	go test ./...

vet:
	go vet ./...

clean:
	rm -rf macproxy dist
