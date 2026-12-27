# Stage 1: Build Zero-CDN React SPA (deterministic lockfile install)
FROM --platform=$BUILDPLATFORM node:24-alpine AS frontend-builder
ARG NPM_REGISTRY=https://registry.npmjs.org
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund --registry=${NPM_REGISTRY}
COPY web/ ./
RUN npm run build

# Stage 2: Build Static Go Binary (CGO_ENABLED=0, pure-Go SQLite WAL + embedded tusd/v2 + embedded SPA)
FROM --platform=$BUILDPLATFORM golang:1.26.11-alpine AS backend-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=2.0.0
ARG COMMIT=prod
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOTOOLCHAIN=local
ENV GOPROXY=${GOPROXY}
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend-builder /src/internal/webui/dist ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -buildvcs=false -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/sharefun ./cmd/sharefun

# Stage 3: Minimal Non-Root Scratch Runtime (~14MB, zero external CDN/registry dependencies at runtime)
FROM scratch
LABEL org.opencontainers.image.title="ShareFUN 2.0"
LABEL org.opencontainers.image.description="Privately owned, ultra-simple file transfer service by Calvin"
COPY --from=backend-builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=backend-builder /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=backend-builder /out/sharefun /sharefun
USER 10001:10001
EXPOSE 18090
ENTRYPOINT ["/sharefun"]
CMD ["serve"]
