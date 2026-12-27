# Haven Makefile —— 固定工程命令入口
# 实际逻辑统一在 scripts/tasks.mjs（跨平台，无第三方依赖），make 只做转发。
#
# Linux / macOS：make <target>      或 npm run <target>
# Windows      ：npm run <target>   （PowerShell / cmd 均可，无需安装 make）
#
#   gen        重新生成 OpenAPI(Go/TS) 产物（生成文件需提交）
#   gen-check  重新生成并校验生成文件与提交一致
#   dev        启动 Go 后端（监听 5555，Go 代码变更自动重编译并重启）
#   dev-web    启动前端 Vite 开发服务器（5556，代理到 5555）
#   dev-all    同时启动后端与前端（后端同样自动重启）
#   test       go test ./...
#   lint       gofmt -l / go vet ./... / 前端 typecheck
#   web        仅构建前端
#   build      构建前端 → 复制到 backend/internal/web/public → 静态编译二进制
#   smoke      运行冒烟测试（scripts/smoke.mjs）
#   bench      运行 Go benchmark（-benchmem）
#   vuln       govulncheck ./...
#   clean      清理 backend/bin 与 web/dist

NODE ?= node

.PHONY: gen gen-check dev dev-web dev-all test lint web build smoke e2e e2e-ssh seed-demo bench vuln clean

gen:
	$(NODE) scripts/tasks.mjs gen

gen-check:
	$(NODE) scripts/tasks.mjs gen-check

dev:
	$(NODE) scripts/tasks.mjs dev

dev-web:
	$(NODE) scripts/tasks.mjs dev-web

dev-all:
	$(NODE) scripts/tasks.mjs dev-all

test:
	$(NODE) scripts/tasks.mjs test

lint:
	$(NODE) scripts/tasks.mjs lint

web:
	$(NODE) scripts/tasks.mjs web

build:
	$(NODE) scripts/tasks.mjs build

smoke:
	$(NODE) scripts/tasks.mjs smoke

e2e:
	$(NODE) scripts/tasks.mjs e2e

e2e-ssh:
	$(NODE) scripts/tasks.mjs e2e-ssh

seed-demo:
	$(NODE) scripts/tasks.mjs seed-demo

bench:
	$(NODE) scripts/tasks.mjs bench

vuln:
	$(NODE) scripts/tasks.mjs vuln

clean:
	$(NODE) scripts/tasks.mjs clean
