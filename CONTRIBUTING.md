# Contributing to ShareFUN

Thank you for your interest in contributing to ShareFUN!

## Prerequisites

- **Go** `1.26` or newer (`CGO_ENABLED=0` pure-Go build)
- **Node.js** `24` (with `npm`)

## Local Development

### 1. Frontend (`web/`)

```bash
cd web
npm ci
npm test
npm run dev
```

To build the embedded production bundle (`internal/webui/dist`):

```bash
cd web
npm run build
```

To build the static GitHub Pages demo (`VITE_DEMO_MODE=1`):

```bash
cd web
VITE_DEMO_MODE=1 VITE_BASE_PATH=/ShareFUN/ VITE_OUT_DIR=dist-pages npm run build
```

### 2. Backend (Go)

```bash
# Run full Go test suite (pure-Go, no CGO)
CGO_ENABLED=0 go test -buildvcs=false ./...

# Build binary
CGO_ENABLED=0 go build -trimpath -buildvcs=false -o bin/sharefun ./cmd/sharefun

# Start local server
./bin/sharefun serve
```

## Engineering Guardrails

- **Zero External Runtime CDNs:** All fonts, icons, JS, and CSS must be self-hosted so ShareFUN works reliably on private networks and in mainland China.
- **Pure-Go Single Binary:** Keep `CGO_ENABLED=0` compatibility intact so releases remain portable across Linux and macOS.
- **Capability Isolation:** Never weaken permission boundaries between Send, blind Receive, and split A/B Relay links.
- **Tests Required:** Include unit/integration tests for backend changes and Vitest coverage for frontend logic.

## Pull Requests

1. Fork the repository and create a feature branch from `main`.
2. Run `cd web && npm test && npm run build` and `CGO_ENABLED=0 go test -buildvcs=false ./...`.
3. Open a clear, focused pull request describing what changed and why.
