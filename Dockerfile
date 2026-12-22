FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/server/ cmd/server/
COPY internal/ internal/
COPY web/assets.go web/
COPY --from=web-builder /src/web/dist web/dist
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -tags embedweb -trimpath -ldflags="-s -w" -o /out/cf-tunnel-panel ./cmd/server

FROM cloudflare/cloudflared:2026.12.0@sha256:cfe98613e211b393c5dd7dfd7adc4d302a16d87d7601b5f193edf343cc1e0254 AS cloudflared

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 1000 app \
    && adduser -D -u 1000 -G app app \
    && mkdir -p /data \
    && chown 1000:1000 /data \
    && chmod 0700 /data
COPY --from=go-builder /out/cf-tunnel-panel /usr/local/bin/cf-tunnel-panel
COPY --from=cloudflared /usr/local/bin/cloudflared /usr/local/bin/cloudflared
ENV NO_AUTOUPDATE=true PANEL_DATA_DIR=/data PANEL_LISTEN_ADDR=:8080
EXPOSE 8080
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/usr/local/bin/cf-tunnel-panel", "-healthcheck"]
USER 1000:1000
ENTRYPOINT ["/usr/local/bin/cf-tunnel-panel"]
