# haven v1 full-stack image（Go 静态后端 + 内嵌前端产物）
# docker build -t haven .
# 国内网络可加：--build-arg NPM_REGISTRY=https://registry.npmmirror.com --build-arg GOPROXY=https://goproxy.cn,direct

ARG NODE_IMAGE=node:24-slim
ARG GO_IMAGE=golang:1.26.5-bookworm
ARG NPM_REGISTRY=https://registry.npmjs.org
ARG GOPROXY=https://proxy.golang.org,direct

# ---------- frontend ----------
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web
ARG NPM_REGISTRY
WORKDIR /web
COPY web/package*.json ./
RUN --mount=type=cache,id=npm-web,target=/root/.npm,sharing=locked \
    npm ci --registry=$NPM_REGISTRY --no-audit --no-fund --prefer-offline
COPY web/ ./
# 类型检查在 CI test job / 本地 npm run lint 中执行，镜像里只打包，省约 30 秒
RUN npm run build:only

# ---------- go build base ----------
FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS go-base
ARG GOPROXY
ARG TARGETARCH
ENV CGO_ENABLED=0 \
    GOOS=linux \
    GOARCH=${TARGETARCH} \
    GOPROXY=${GOPROXY} \
    GOTOOLCHAIN=local
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,id=gomod,target=/go/pkg/mod \
    go mod download

# 本地/完整构建：编译时嵌入上面 web 阶段产物
FROM go-base AS go-build
COPY backend/ ./
COPY --from=web /web/dist/. ./internal/web/public/
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,id=gomod,target=/go/pkg/mod \
    go build -trimpath -ldflags "-s -w" -o /out/haven ./cmd/haven && \
    mkdir -p /out/data && chmod 0755 /out/data

# ---------- runtime base ----------
# distroless static 自带 CA 证书与时区；Go 二进制另有内嵌 tzdata，非 root 运行。
FROM gcr.io/distroless/static-debian12:nonroot AS runtime-base
ENV HOST=0.0.0.0 \
    PORT=5555 \
    HAVEN_DATA_DIR=/data
WORKDIR /app
USER nonroot:nonroot
EXPOSE 5555
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/haven", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/haven"]
CMD ["serve"]

# ---------- runtime-dist: CI 复用预构建后端二进制（已内嵌前端） ----------
# 二进制由 CI 的 prepare-server job 用原生 Go 工具链交叉编译并通过 artifact 传入，
# 不再在 Docker buildx 里冷编译（cache mount 不会被 type=gha 缓存导出）。
# buildx 命名上下文 havendist 指向只包含 haven 可执行文件的目录。
FROM runtime-base AS runtime-dist
COPY --from=havendist --chown=nonroot:nonroot /haven /usr/local/bin/haven
COPY --chown=nonroot:nonroot backend/internal/web/public/.gitkeep /data/.gitkeep

# ---------- runtime: 本地 / 完整构建（默认目标，必须是最后一个 stage） ----------
FROM runtime-base AS runtime
COPY --from=go-build --chown=nonroot:nonroot /out/haven /usr/local/bin/haven
COPY --from=go-build --chown=nonroot:nonroot /out/data /data
