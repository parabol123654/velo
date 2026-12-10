# Stage 1: Build Frontend SPA (on the build machine: the output is the same for every platform)
FROM --platform=$BUILDPLATFORM node:22-alpine@sha256:2dcba0c1231f6aeb65339ab6c76a46f4c1e5f697de5a48243abdcbf50edbc498 AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# Stage 2: Build Pure-Go Static Binary (No CGO), cross-compiled for the target platform
FROM --platform=$BUILDPLATFORM golang:1.26-alpine@sha256:7092ef53ed1c692a612acc4547cd4f7779deff8936f5e12bd0da12e61fc06b95 AS go-builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
COPY --from=web-builder /src/web/dist ./web/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags="-s -w -X github.com/parabol123654/velo/internal/version.Version=${VERSION}" \
    -o /out/velo ./cmd/velo

# Stage 3: Minimal Runtime
FROM alpine:3.21@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
LABEL org.opencontainers.image.source=https://github.com/parabol123654/velo
LABEL org.opencontainers.image.description="Velo: a self-hosted issue tracker for small teams and their coding agents"
LABEL org.opencontainers.image.licenses=MIT
# The MCP Registry checks that the image belongs to the server.json name.
LABEL io.modelcontextprotocol.server.name="io.github.parabol123654/velo"
RUN apk add --no-cache ca-certificates \
    && addgroup -S -g 10001 velo \
    && adduser -S -D -u 10001 -G velo velo \
    && mkdir /data && chown velo:velo /data
WORKDIR /app
COPY --from=go-builder /out/velo /usr/local/bin/velo
# Not root: a new named volume takes /data's owner; a bind mount needs --user
# or chown 10001:10001, and data made by an older image a chown (README).
USER velo
VOLUME ["/data"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/api/health || exit 1
ENTRYPOINT ["velo", "serve", "--addr", ":8080", "--data", "/data"]
