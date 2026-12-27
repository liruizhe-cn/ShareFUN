<div align="center">

<img src="./brand/ShareFUN.svg" alt="ShareFUN Logo" width="84" height="84" />

# ShareFUN 2.0

**简洁、克制、完全属于你的私人文件中转站**  
*A beautifully simple, privately owned file transfer service — by Calvin*

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)
[![Release](https://img.shields.io/github/v/release/liruizhe-cn/ShareFUN?label=Release&color=1d4ed8)](https://github.com/liruizhe-cn/ShareFUN/releases)
[![Live Demo](https://img.shields.io/badge/Live%20Demo-GitHub%20Pages-0ea5e9)](https://liruizhe-cn.github.io/ShareFUN/)
[![Go](https://img.shields.io/badge/Backend-Go%20Single%20Binary-00ADD8)](./go.mod)

**简体中文** · [English](./README.en.md) · [日本語](./README.ja.md)

</div>

---

## ✨ 在线体验（无需安装）

立即访问 GitHub Pages 在线体验完整界面（欢迎页、四语切换、发送、盲收件、中转 A/B 拆链、文件库与成员管理）：

- **在线体验地址**：👉 **[https://liruizhe-cn.github.io/ShareFUN/](https://liruizhe-cn.github.io/ShareFUN/)**
- **演示账号**：`test`
- **演示密码**：`test`（登录页已自动填入，一键即可体验）

> 提示：GitHub Pages 在线体验完全运行于您的浏览器本地内存，不上传任何真实文件到外部服务器，刷新或关闭标签页后自动重置。

---

## 📸 界面预览

<div align="center">
  <img src="./screenshots/Desktop.png" alt="ShareFUN 2.0 桌面端工作台" width="88%" />
  <br /><br />
  <img src="./screenshots/Relay.png" alt="ShareFUN 2.0 中转双链控制" width="54%" />
  &nbsp;&nbsp;
  <img src="./screenshots/Mobile.png" alt="ShareFUN 2.0 移动端界面" width="30%" />
</div>

---

## 🚀 一条指令小白安装（自动补齐缺失依赖）

无需手动安装 Go、Node.js 或 Docker。支持 **macOS（Apple Silicon / Intel）** 与 **Linux（x86_64）**，脚本会自动检测系统、补齐缺失依赖（`curl` / `unzip` / `coreutils`）、解除 macOS 隔离属性并启动服务：

```bash
curl -fsSL https://raw.githubusercontent.com/liruizhe-cn/ShareFUN/main/install.sh | bash
```

**中国大陆网络加速指令：**

```bash
GH_PROXY=https://gh-proxy.com/ curl -fsSL https://gh-proxy.com/https://raw.githubusercontent.com/liruizhe-cn/ShareFUN/main/install.sh | GH_PROXY=https://gh-proxy.com/ bash
```

安装完成后，按终端提示读取一次性管理员初始化令牌并打开 `http://127.0.0.1:18090/setup` 创建管理员账号即可使用。

> 也可以直接前往 [Releases 页面](https://github.com/liruizhe-cn/ShareFUN/releases) 手动下载 `ShareFUN-2.0-Release-Mac.zip` 或 `ShareFUN-2.0-Release-Linux-x64.zip`。

---

## 🎯 三大核心文件流向

打开 ShareFUN，围绕最真实的三种交换场景设计，**访客全程免注册、免邮箱、免登录**：

| 模式 | 流向 | 典型场景 | 权限与安全边界 |
| :--- | :--- | :--- | :--- |
| **Send 发送** | 我 → 对方 | 拖入文件/文件夹，立即生成下载链接与二维码 | 仅允许下载与在线预览，支持提取码、有效期、下载次数上限与随时撤销 |
| **Receive 收件** | 对方 → 我 | 生成固定/临时/一次性收件箱链接，微信发给对方 | **严格盲收件**：访客只传不看，绝对无法看到他人已上传的文件或你的文件库 |
| **Relay 中转** | A → B | 授权双方通过你的服务器交换大文件（如 30GB 视频工程） | **A/B 权限分离**：A 链接只写不读，B 链接只读不写；可单独暂停或撤销 A 而不影响 B 下载；支持手动开启双向房间 |

---

## 🛠 核心工程特性

- **单二进制零外部依赖**：纯 Go (`CGO_ENABLED=0`) 编译，内置 SQLite WAL、嵌入式 `tusd/v2` 分块断点续传引擎与前端静态资源。
- **真正的大文件可靠传输**：全链路流式读写，避免完整文件进入内存；支持断点续传、页面刷新恢复、HTTP Range 断点下载与流式 ZIP 打包；无 10GB 固定上限，按磁盘容量自由配置。
- **中国大陆零境外依赖**：所有 JS、CSS、图标与 Manrope 字体完全本地打包，内网/弱网环境秒开。
- **四语言原生支持**：简体中文、繁體中文、English、日本語即时切换，涵盖欢迎页、工作台、访客页及全部错误提示。
- **完善的安全与多用户体系**：高熵随机能力令牌、同源脚本执行隔离、管理员 TOTP 双因素认证、成员配额与能力边界隔离、回收站与完整备份校验（`backup` / `verify-restore`）。
- **独立移动端设计**：针对 iPhone Safari、微信内置浏览器、Android Chrome 深度适配底部交互、安全区域与文件选择。

---

## 🐳 Docker Compose 部署

适合希望使用容器部署在 Linux 服务器或 NAS 上的用户：

```bash
git clone https://github.com/liruizhe-cn/ShareFUN.git
cd ShareFUN
cp .env.example .env
chmod 600 .env
docker compose up -d --build
```

首次启动后读取一次性初始化令牌：

```bash
cat ./data/meta/.setup-token
```

更多生产环境反代（Caddy / Nginx）、systemd 常驻、定时备份与回滚指南，请参阅 [DEPLOYMENT.md](./DEPLOYMENT.md)。

---

## 🔒 安全边界说明

- **非端到端加密（E2EE）**：服务端需处理明文文件以支持断点续传、HTTP Range、流式 ZIP 与在线预览；如需落盘加密请启用宿主机磁盘加密。
- **非网络层匿名**：访客免注册、免个人信息，但服务端与反代仍会处理传输层 IP 用于限流与防滥用。
- **生产建议**：公网部署请务必前置 HTTPS 反向代理，配置 `SHAREFUN_PUBLIC_URL` 与精确的 `SHAREFUN_TRUSTED_PROXIES`，并为管理员开启 TOTP 二步验证。详见 [SECURITY.md](./SECURITY.md)。

---

## 🤝 贡献者

- **Calvin** ([@liruizhe-cn](https://github.com/liruizhe-cn)) — 项目发起人、产品定义与维护者
- **Antigravity** (Google DeepMind) — 架构设计、交互与多语言实现、开源发布工程
- **Codex** (OpenAI) — 工程协作、可靠性审查、测试与性能打磨

---

## 📄 开源协议与致谢

- 本项目基于 **[MIT License](./LICENSE)** 开源，可自由用于个人自建、二次开发与商业部署。
- 内置字体 **Manrope** 遵循 [SIL Open Font License 1.1](./web/public/fonts/LICENSE)。
- 底层分块传输基于 [tus / tusd](https://github.com/tus/tusd)。

<div align="center">
  <br />
  <sub>Made with care by Calvin · ShareFUN 2.0</sub>
</div>
