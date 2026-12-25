# Haven Makefile —— 固定工程命令入口
# 约定：
#   make gen    重新生成 OpenAPI(Go/TS) 产物（生成文件需提交）
#   make dev    启动 Go 后端（监听 5555）；前端另开 npm --prefix web run dev（5556 代理到 5555）
#   make test   go test ./...
#   make lint   gofmt -l / go vet ./... / 前端 typecheck
#   make build  构建前端 → 复制到 backend/internal/web/public → 静态编译二进制
#   make web    仅构建前端
#   make bench  运行 Go benchmark（-benchmem）
#   make vuln   govulncheck ./...

SHELL := /bin/sh
BIN := backend/bin/haven
GO_PROXY ?= https://goproxy.cn,direct
ENV_PREFIX := CGO_ENABLED=0 GOFLAGS=-mod=mod GOPROXY=$(GO_PROXY)
OAPI_CODEGEN := go tool oapi-codegen

.PHONY: gen gen-check dev test lint web build smoke bench vuln clean

gen:
	cd backend && $(OAPI_CODEGEN) -config ../api/oapi-codegen.yaml ../api/openapi.yaml
	cd web && npx openapi-typescript ../api/openapi.yaml -o src/api/generated/schema.d.ts

gen-check: gen
	@git diff --exit-code -- api/openapi.yaml backend/internal/httpapi/openapi/openapi.gen.go web/src/api/generated/schema.d.ts || (echo "生成文件与提交不一致，请运行 make gen 并提交" && exit 1)

dev:
	cd backend && HAVEN_DATA_DIR=$${HAVEN_DATA_DIR:-../app_data} LOG_LEVEL=$${LOG_LEVEL:-debug} go run ./cmd/haven serve

test:
	cd backend && go test ./...

lint:
	@test -z "$$(cd backend && gofmt -l .)" || (echo "需要 gofmt: $$(cd backend && gofmt -l .)" && exit 1)
	cd backend && go vet ./...
	npm --prefix web run typecheck

web:
	npm --prefix web run build

build: web
	rm -rf backend/internal/web/public/* && cp -r web/dist/. backend/internal/web/public/ && touch backend/internal/web/public/.gitkeep
	mkdir -p backend/bin
	cd backend && $(ENV_PREFIX) go build -trimpath -ldflags "-s -w" -o bin/haven ./cmd/haven
	@echo "built $(BIN)"

smoke:
	node scripts/smoke.mjs

bench:
	cd backend && go test ./... -run '^$$' -bench . -benchmem

vuln:
	cd backend && go vet ./... && (command -v govulncheck >/dev/null && govulncheck ./... || echo "govulncheck 未安装，跳过")

clean:
	rm -rf backend/bin web/dist
