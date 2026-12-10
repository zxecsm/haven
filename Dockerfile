# haven v1 full-stack image
# docker build -t haven .
# 国内网络可加：--build-arg NPM_REGISTRY=https://registry.npmmirror.com

ARG NODE_IMAGE=node:24-slim
ARG NPM_REGISTRY=https://registry.npmjs.org

# ---------- frontend ----------
# 前端产物与 CPU 架构无关，多架构构建时只在构建平台跑一次
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web
ARG NPM_REGISTRY

WORKDIR /web
COPY web/package*.json ./
RUN --mount=type=cache,id=npm-web,target=/root/.npm,sharing=locked \
    npm ci --registry=$NPM_REGISTRY --no-audit --no-fund
COPY web/ ./
# 类型检查放到 CI 的 test job（与镜像构建并行），这里只打包
RUN npm run build:only

# ---------- backend build (typecheck + bundle) ----------
# 产物是纯 JS / 单文件 bundle，与 CPU 架构无关，同样只在构建平台跑一次。
# 不用安装 python3/make/g++：sharp、@node-rs/argon2 都有预编译平台包，
# better-sqlite3 也不带 install script，不需要 node-gyp 现场编译。
# 如果将来某个依赖真的需要编译，在这里补一行 apt-get install python3 make g++。
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS server-build
ARG NPM_REGISTRY

WORKDIR /app
COPY server/package*.json ./
RUN --mount=type=cache,id=npm-server,target=/root/.npm,sharing=locked \
    npm ci --registry=$NPM_REGISTRY --no-audit --no-fund
COPY server/ ./
RUN npm run typecheck && npm run build

# ---------- production dependencies ----------
# 包含原生模块（sharp / better-sqlite3 / argon2），必须按目标架构安装
FROM ${NODE_IMAGE} AS server-deps
ARG NPM_REGISTRY
ARG TARGETARCH

WORKDIR /app
COPY server/package*.json ./
RUN --mount=type=cache,id=npm-prod-$TARGETARCH,target=/root/.npm,sharing=locked \
    npm ci --omit=dev --registry=$NPM_REGISTRY --no-audit --no-fund

# ---------- runtime ----------
FROM ${NODE_IMAGE} AS runtime

ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=5555 \
    HAVEN_DATA_DIR=/data \
    HAVEN_PUBLIC_DIR=/app/public \
    NPM_CONFIG_UPDATE_NOTIFIER=false

WORKDIR /app

COPY --from=server-deps  /app/node_modules ./node_modules
COPY --from=server-build /app/dist ./dist
COPY --from=web         /web/dist ./public
COPY server/package.json ./

RUN mkdir -p /data
EXPOSE 5555
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD node -e "const net=require('net');const s=net.connect(Number(process.env.PORT||5555),'127.0.0.1',()=>{s.end();process.exit(0)});s.on('error',()=>process.exit(1));setTimeout(()=>process.exit(1),3000)"

# 不装 tini：server.ts 自己处理 SIGTERM / SIGINT，进程内也没有 child_process 子进程。
# 将来如果引入会 spawn 子进程的功能，再补 tini 并恢复 ENTRYPOINT。
CMD ["node", "dist/server.js"]
