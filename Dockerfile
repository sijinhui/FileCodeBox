# 第一阶段：构建前端主题
# 前端产物与 CPU 架构无关，使用原生构建平台避免在 QEMU 中运行 Node/pnpm。
FROM --platform=$BUILDPLATFORM node:24-alpine AS frontend-builder

ARG FRONTEND_2024_REF=3dbc857b43d6b43d7a5d57a6e4dfed45ae310bb2
ARG FRONTEND_2023_REF=81ec1cb2b525d805064dafcdedc544ba1286e29b

RUN apk add --no-cache git python3 make g++

# 固定 pnpm 版本，不依赖 Node 镜像附带的 Corepack。
RUN npm install --global pnpm@9.15.9

WORKDIR /build

COPY frontend/passkey.mjs /build/auth/passkey.mjs
COPY frontend/passkeys/ /build/auth/passkeys/
COPY frontend/wallpaper/ /build/wallpaper/

# 克隆并构建固定版本的 2024 主题
RUN git clone --filter=blob:none --no-checkout https://github.com/vastsa/FileCodeBoxFronted.git /build/fronted-2024 && \
    cd /build/fronted-2024 && \
    git fetch --depth 1 origin "${FRONTEND_2024_REF}" && \
    git checkout --detach FETCH_HEAD && \
    node /build/auth/passkey.mjs . && \
    node /build/wallpaper/install.mjs . && \
    pnpm install --frozen-lockfile --prod=false && \
    VITE_GIT_COMMIT="$(git rev-parse HEAD)" pnpm run build

# 克隆并构建固定版本的 2023 主题
RUN git clone --filter=blob:none --no-checkout https://github.com/vastsa/FileCodeBoxFronted2023.git /build/fronted-2023 && \
    cd /build/fronted-2023 && \
    git fetch --depth 1 origin "${FRONTEND_2023_REF}" && \
    git checkout --detach FETCH_HEAD && \
    npm install --legacy-peer-deps && \
    npm run build

# 仅在构建阶段使用 ImageMagick 生成标签页和安装图标。
RUN apk add --no-cache imagemagick

# 构建独立的浮光主题，复用 2024 的上传、取件、记录和管理后台。
COPY frontend/ /build/glass/
RUN cd /build/fronted-2024 && \
    node /build/glass/install.mjs . && \
    pnpm run check:architecture && pnpm run type-check && \
    VITE_GIT_COMMIT="$(git rev-parse HEAD)" pnpm exec vite build --outDir /build/FileCodeBox/themes/glass --emptyOutDir
RUN node /build/glass/icons.mjs /build/fronted-2023/dist /build/FileCodeBox/themes/2024 /build/FileCodeBox/themes/glass

FROM scratch AS themes
COPY --from=frontend-builder /build/FileCodeBox/themes/2024 /2024
COPY --from=frontend-builder /build/fronted-2023/dist /2023
COPY --from=frontend-builder /build/FileCodeBox/themes/glass /glass

FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY assets.go VERSION ./
COPY cmd/ cmd/
COPY internal/ internal/
COPY pkg/ pkg/
COPY --from=themes / themes/
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -trimpath -ldflags="-s -w" -o /out/filecodebox ./cmd/server

FROM debian:bookworm-slim
COPY --from=backend /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
WORKDIR /app
COPY --from=backend /out/filecodebox /usr/local/bin/filecodebox
ARG APP_VERSION
ARG VCS_REF=unknown
ARG FRONTEND_2024_REF=3dbc857b43d6b43d7a5d57a6e4dfed45ae310bb2
ARG FRONTEND_2023_REF=81ec1cb2b525d805064dafcdedc544ba1286e29b
LABEL org.opencontainers.image.version="${APP_VERSION}" \
      org.opencontainers.image.revision="${VCS_REF}" \
      org.opencontainers.image.filecodebox.frontend-2024-revision="${FRONTEND_2024_REF}" \
      org.opencontainers.image.filecodebox.frontend-2023-revision="${FRONTEND_2023_REF}"
ENV APP_VERSION="${APP_VERSION}" APP_ENV=production TZ=Asia/Shanghai LOG_LEVEL=warning ACCESS_LOG=false
EXPOSE 12345
ENTRYPOINT ["filecodebox"]
