# haven v1 full-stack image
# docker build -t haven .

# ---------- frontend ----------
FROM node:24-slim AS web
WORKDIR /web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# ---------- server build base ----------
FROM node:24-slim AS server-base
RUN apt-get update \
    && apt-get install -y --no-install-recommends python3 make g++ \
    && rm -rf /var/lib/apt/lists/*

# ---------- backend build (typecheck + tests) ----------
FROM server-base AS server-build
WORKDIR /app
COPY server/package*.json ./
RUN npm ci
COPY server/ ./
RUN npm run typecheck && npm run test && npm run build

# ---------- production dependencies ----------
FROM server-base AS server-deps
WORKDIR /app
COPY server/package*.json ./
RUN npm ci --omit=dev

# ---------- runtime ----------
FROM node:24-slim AS runtime

ENV NODE_ENV=production \
    HOST=0.0.0.0 \
    PORT=5555 \
    HAVEN_DATA_DIR=/data \
    HAVEN_PUBLIC_DIR=/app/public

WORKDIR /app
RUN apt-get update \
    && apt-get install -y --no-install-recommends tini \
    && rm -rf /var/lib/apt/lists/*

COPY --from=server-deps  /app/node_modules ./node_modules
COPY --from=server-build /app/dist ./dist
COPY --from=web         /web/dist ./public
COPY server/package.json ./

RUN mkdir -p /data && chown -R node:node /data /app
USER node
EXPOSE 5555
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD node -e "const net=require('net');const s=net.connect(Number(process.env.PORT||5555),'127.0.0.1',()=>{s.end();process.exit(0)});s.on('error',()=>process.exit(1));setTimeout(()=>process.exit(1),3000)"

ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["node", "dist/server.js"]
