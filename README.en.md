<div align="center">

<img src="./brand/ShareFUN.svg" alt="ShareFUN Logo" width="84" height="84" />

# ShareFUN 2.0

**A beautifully simple, privately owned file transfer service — by Calvin**

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)
[![Release](https://img.shields.io/github/v/release/liruizhe-cn/ShareFUN?label=Release&color=1d4ed8)](https://github.com/liruizhe-cn/ShareFUN/releases)
[![Live Demo](https://img.shields.io/badge/Live%20Demo-GitHub%20Pages-0ea5e9)](https://liruizhe-cn.github.io/ShareFUN/)
[![Go](https://img.shields.io/badge/Backend-Go%20Single%20Binary-00ADD8)](./go.mod)

[简体中文](./README.md) · **English** · [日本語](./README.ja.md)

</div>

---

## ✨ Live Online Demo (Zero Setup)

Explore the full ShareFUN 2.0 interface right in your browser on GitHub Pages — including the animated Welcome Page, 4-language switcher, Send, Blind Receive, Relay A/B split links, Library, and Member management:

- **Live Demo URL**: 👉 **[https://liruizhe-cn.github.io/ShareFUN/](https://liruizhe-cn.github.io/ShareFUN/)**
- **Demo Username**: `test`
- **Demo Password**: `test` *(pre-filled on the sign-in screen for one-click access)*

> Note: The GitHub Pages demo runs 100% locally inside your browser session with an in-memory virtual store — no files ever leave your device, and refreshing/closing resets the sandbox cleanly.

---

## 📸 Screenshots

<div align="center">
  <img src="./screenshots/Desktop.png" alt="ShareFUN 2.0 Desktop Workspace" width="88%" />
  <br /><br />
  <img src="./screenshots/Relay.png" alt="ShareFUN 2.0 Relay Split Links" width="54%" />
  &nbsp;&nbsp;
  <img src="./screenshots/Mobile.png" alt="ShareFUN 2.0 Mobile UI" width="30%" />
</div>

---

## 🚀 One-Line Beginner Installer (Auto-Installs Missing Dependencies)

No Go, Node.js, or Docker required. Works on **macOS (Apple Silicon / Intel)** and **Linux (x86_64)** — automatically detects your OS, installs missing dependencies (`curl`, `unzip`, `coreutils`), clears macOS Gatekeeper quarantine, and starts the server:

```bash
curl -fsSL https://raw.githubusercontent.com/liruizhe-cn/ShareFUN/main/install.sh | bash
```

**China / Slow-GitHub Accelerated Command:**

```bash
GH_PROXY=https://gh-proxy.com/ curl -fsSL https://gh-proxy.com/https://raw.githubusercontent.com/liruizhe-cn/ShareFUN/main/install.sh | GH_PROXY=https://gh-proxy.com/ bash
```

Once installed, read your one-time setup token as printed by the installer and open `http://127.0.0.1:18090/setup` to create your owner account.

> Prebuilt archives (`ShareFUN-2.0-Release-Mac.zip` & `ShareFUN-2.0-Release-Linux-x64.zip`) are also available on the [Releases page](https://github.com/liruizhe-cn/ShareFUN/releases).

---

## 🎯 Three Core Transfer Modes

Designed around how people actually exchange files. **Guests never need an account, email address, or sign-up:**

| Mode | Flow | Use Case | Security & Capability Boundary |
| :--- | :--- | :--- | :--- |
| **Send** | You → Others | Drop files or folders, get an instant link & QR code | Download & preview only. Supports passcodes, expiry, download caps, and instant revocation |
| **Receive** | Others → You | Share a permanent, temporary, or one-time drop link | **Strict blind inbox**: guests upload without ever listing, viewing, or touching other submissions |
| **Relay** | Person A → Person B | Authorize two parties to exchange huge files (e.g., 30 GB video projects) via your server | **Split A/B capabilities**: Link A is blind upload-only; Link B is download-only. Pause or revoke A without interrupting B. Optional opt-in bidirectional room |

---

## 🛠 Key Engineering Highlights

- **Single Pure-Go Binary (`CGO_ENABLED=0`)**: Embedded SQLite WAL, embedded `tusd/v2` resumable upload engine, and embedded React SPA — zero external database or runtime dependencies.
- **Built for Huge Files**: End-to-end streaming I/O (never buffers whole files in RAM), resumable chunked uploads, HTTP Range downloads, streaming ZIP archives, and configurable disk limits (no hardcoded 10 GB cap).
- **Zero External Runtime CDNs**: All JS, CSS, icons, and Manrope fonts are self-hosted — loads instantaneously on LANs, private Tailscale networks, and in mainland China.
- **Native 4-Language UI**: Instant switching across Simplified Chinese, Traditional Chinese, English, and Japanese.
- **Multi-User & Hardened Security**: High-entropy capability tokens, TOTP 2FA, per-member quotas and permissions, Trash/Restore, and verifiable backups (`backup` / `verify-restore`).
- **Mobile-First Craft**: Purpose-built touch ergonomics for iPhone Safari, Android Chrome, and WeChat's in-app browser.

---

## 🐳 Docker Compose Deployment

```bash
git clone https://github.com/liruizhe-cn/ShareFUN.git
cd ShareFUN
cp .env.example .env
chmod 600 .env
docker compose up -d --build
```

Read the first-boot setup token:

```bash
cat ./data/meta/.setup-token
```

See [DEPLOYMENT.md](./DEPLOYMENT.md) for Caddy/Nginx HTTPS reverse-proxy templates, systemd service setup, and backup/restore runbooks.

---

## 🔒 Security Model

- **Not End-to-End Encrypted (E2EE)**: The server handles plaintext files to provide resumable uploads, HTTP Range downloads, streaming ZIPs, and previews. Use host disk encryption if you require encryption at rest.
- **Not an Anonymity Network**: Guest flows collect zero personal identity, though transport-layer IPs are still observed for rate limiting.
- **Production Checklist**: Always deploy behind HTTPS, configure `SHAREFUN_PUBLIC_URL` and `SHAREFUN_TRUSTED_PROXIES`, and enable TOTP 2FA. See [SECURITY.md](./SECURITY.md).

---

## 🤝 Contributors

- **Calvin** ([@liruizhe-cn](https://github.com/liruizhe-cn)) — Creator, Product Vision & Maintainer
- **Antigravity** (Google DeepMind) — Architecture, UI/UX, Multilingual Engineering & Open-Source Release
- **Codex** (OpenAI) — Co-Engineering, Reliability Audits, Regression Testing & Hardening

---

## 📄 License & Credits

- Released under the **[MIT License](./LICENSE)**.
- Bundled **Manrope** font is licensed under [SIL Open Font License 1.1](./web/public/fonts/LICENSE).
- Powered by [tus / tusd](https://github.com/tus/tusd) for resumable uploads.
