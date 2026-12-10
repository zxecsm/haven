# haven v1 full-stack image
# docker build -t haven .
# 国内网络可加：--build-arg NPM_REGISTRY=https://registry.npmmirror.com
# 需要 BuildKit（docker buildx / docker compose v2 默认开启）才能拿到 TARGETARCH，
# 多架构构建也依赖它；用旧版 builder 时会退化成保留全部预编译二进制，仍然可用。

ARG NODE_IMAGE=node:24-slim
ARG NPM_REGISTRY=https://registry.npmjs.org

# ---------- frontend ----------
# 前端产物与 CPU 架构无关。本地多架构构建时只在构建平台跑一次；CI 里由 prepare job
# 构建后通过命名上下文直接复用（见下面的 runtime-dist），连这个阶段都不会执行。
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web
ARG NPM_REGISTRY

WORKDIR /web
COPY web/package*.json ./
RUN --mount=type=cache,id=npm-web,target=/root/.npm,sharing=locked \
    npm ci --registry=$NPM_REGISTRY --no-audit --no-fund --prefer-offline
COPY web/ ./
# 类型检查放到 CI 的 test job（与镜像构建并行），这里只打包
RUN npm run build:only

# ---------- backend build (typecheck + bundle) ----------
# 产物是纯 JS / 单文件 bundle，与 CPU 架构无关，同样只在构建平台跑一次。
#
# --ignore-scripts 的理由：这一阶段只需要 tsc + esbuild。esbuild 的可执行文件来自
# @esbuild/linux-* 可选依赖包，不依赖它自己的 postinstall；better-sqlite3 / sharp /
# argon2 都会被 esbuild 的 --packages=external 保持外部引用，构建时不需要任何原生
# 二进制。跳过 install 脚本既省时间，也避免在缺少 python3/make/g++ 的 slim 镜像里
# 触发 node-gyp。
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS server-build
ARG NPM_REGISTRY

WORKDIR /app
COPY server/package*.json ./
RUN --mount=type=cache,id=npm-server,target=/root/.npm,sharing=locked \
    npm ci --registry=$NPM_REGISTRY --no-audit --no-fund --prefer-offline --ignore-scripts
COPY server/ ./
RUN npm run typecheck && npm run build

# ---------- production dependencies ----------
# 三个原生模块都随包自带预编译二进制，不需要 node-gyp 现场编译：
#   better-sqlite3  → prebuilds/linux-{x64,arm64}.node（Node-API，跨 Node 版本可用）
#   sharp           → @img/sharp-linux-{x64,arm64} 可选依赖
#   @node-rs/argon2 → @node-rs/argon2-linux-{x64,arm64}-gnu 可选依赖
#
# 之前构建失败的真正原因：better-sqlite3 的 package.json 里虽然有 "gypfile": false
# 且没有 install 脚本，但 npm ci 只按 package-lock.json 还原依赖树，锁文件不记录
# gypfile，于是 npm 把它当成“有 binding.gyp 却没有安装脚本”的包，自动注入
# `node-gyp rebuild`；node:24-slim 里没有 python3/make/g++，编译必然失败。
# 用 --ignore-scripts 跳过这次多余的编译，直接用包内自带的预编译二进制。
#
# 注意：本阶段必须跑在目标架构上（CI 用原生 runner；若回退到 QEMU，可选依赖会装成
# 错误架构）。加了 --ignore-scripts 后也不需要镜像自带的编译工具链，镜像更小更快。
# 将来如果引入没有预编译产物的原生依赖，再在这一阶段补
# `apt-get install python3 make g++` 并去掉对应的 --ignore-scripts。
FROM ${NODE_IMAGE} AS server-deps
ARG NPM_REGISTRY
ARG TARGETARCH

WORKDIR /app
COPY server/package*.json ./
RUN --mount=type=cache,id=npm-prod-$TARGETARCH,target=/root/.npm,sharing=locked \
    npm ci --omit=dev --registry=$NPM_REGISTRY --no-audit --no-fund --prefer-offline --ignore-scripts

# 瘦身 + 自检：
#   1. 删掉运行时不用的文档、类型声明、sourcemap、测试/示例（保留 LICENSE/NOTICE）；
#   2. 只保留目标架构的 better-sqlite3 预编译二进制（去掉 darwin/win32/musl 和另一个
#      Linux 架构，约 14 MB）；
#   3. 删掉只有源码编译才会用到的 src / deps / binding.gyp（约 10 MB）；
#   4. 再加载三个原生模块做冒烟测试：预编译二进制缺失或架构不对时在构建期就失败，
#      而不是等容器跑起来才报错。
RUN set -eux; \
    cd /app/node_modules; \
    find . -type f \( -name '*.md' -o -name '*.markdown' -o -name '*.map' \
        -o -name '*.d.ts' -o -name '*.d.mts' -o -name '*.d.cts' \) \
      ! -iname 'license*' ! -iname 'notice*' ! -iname 'copying*' -delete; \
    find . -mindepth 2 -type d \( -name test -o -name tests -o -name __tests__ \
        -o -name docs -o -name examples -o -name example \) -prune -exec rm -rf {} +; \
    cd /app/node_modules/better-sqlite3; \
    rm -rf src deps binding.gyp; \
    cd prebuilds; \
    case "$TARGETARCH" in \
      arm64) keep="linux-arm64.node" ;; \
      amd64) keep="linux-x64.node" ;; \
      *)     keep="" ;; \
    esac; \
    if [ -n "$keep" ]; then \
      for f in *.node; do [ "$f" = "$keep" ] || rm -f "$f"; done; \
    fi; \
    cd /app; \
    node -e "require('better-sqlite3')(':memory:').close(); require('sharp'); require('@node-rs/argon2'); console.log('native modules ok:', process.arch)"

# ---------- runtime base ----------
# 运行镜像的共用底座：Node 运行时 + 生产依赖。下面两个最终镜像都从这里开始，
# node_modules 这一层只会构建一次。
FROM ${NODE_IMAGE} AS runtime-base

ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=5555 \
    HAVEN_DATA_DIR=/data \
    HAVEN_PUBLIC_DIR=/app/public \
    NPM_CONFIG_UPDATE_NOTIFIER=false

WORKDIR /app

COPY --from=server-deps /app/node_modules ./node_modules
COPY server/package.json ./

RUN mkdir -p /data

# 运行时不跑 npm（CMD 直接 node dist/server.js），删掉 npm / corepack 省约 15 MB
RUN rm -rf /usr/local/lib/node_modules/npm \
           /usr/local/lib/node_modules/corepack \
           /usr/local/bin/npm /usr/local/bin/npx /usr/local/bin/corepack

# ---------- runtime-dist: CI 复用预构建产物 ----------
# 前端产物和 server bundle 与 CPU 架构无关。CI 里由 prepare-web / prepare-server
# 两个 job 各构建一次，再用命名上下文传进来（--build-context webdist=...
# --build-context serverdist=...），每个架构的镜像构建只剩“装生产依赖 + 拷文件”，
# 不再重复跑 vite / tsc / esbuild。
# 需要 buildx：docker build --target runtime-dist --build-context webdist=... .
FROM runtime-base AS runtime-dist

COPY --from=webdist    . ./public/
COPY --from=serverdist . ./dist/

EXPOSE 5555
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD node -e "const net=require('net');const s=net.connect(Number(process.env.PORT||5555),'127.0.0.1',()=>{s.end();process.exit(0)});s.on('error',()=>process.exit(1));setTimeout(()=>process.exit(1),3000)"

CMD ["node", "dist/server.js"]

# ---------- runtime: 本地 / 完整构建（默认目标，必须是最后一个 stage） ----------
FROM runtime-base AS runtime

COPY --from=server-build /app/dist ./dist
COPY --from=web         /web/dist ./public

EXPOSE 5555
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD node -e "const net=require('net');const s=net.connect(Number(process.env.PORT||5555),'127.0.0.1',()=>{s.end();process.exit(0)});s.on('error',()=>process.exit(1));setTimeout(()=>process.exit(1),3000)"

# 不装 tini：server.ts 自己处理 SIGTERM / SIGINT，进程内也没有 child_process 子进程。
# 将来如果引入会 spawn 子进程的功能，再补 tini 并恢复 ENTRYPOINT。
CMD ["node", "dist/server.js"]
