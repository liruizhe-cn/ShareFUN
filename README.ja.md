<div align="center">

<img src="./brand/ShareFUN.svg" alt="ShareFUN Logo" width="84" height="84" />

# ShareFUN 2.0

**美しくシンプル、完全にあなた自身のプライベートファイル転送プラットフォーム**  
*A beautifully simple, privately owned file transfer service — by Calvin*

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](./LICENSE)
[![Release](https://img.shields.io/github/v/release/liruizhe-cn/ShareFUN?label=Release&color=1d4ed8)](https://github.com/liruizhe-cn/ShareFUN/releases)
[![Live Demo](https://img.shields.io/badge/Live%20Demo-GitHub%20Pages-0ea5e9)](https://liruizhe-cn.github.io/ShareFUN/)
[![Go](https://img.shields.io/badge/Backend-Go%20Single%20Binary-00ADD8)](./go.mod)

[简体中文](./README.md) · [English](./README.en.md) · **日本語**

</div>

---

## ✨ オンラインデモ（インストール不要）

GitHub Pages 上で ShareFUN 2.0 の全機能（ウェルカムページ、4言語切替、送信・ブラインド受信・リレー A/B 分離リンク、ライブラリ、メンバー管理）を今すぐ体験できます：

- **ライブデモ URL**：👉 **[https://liruizhe-cn.github.io/ShareFUN/](https://liruizhe-cn.github.io/ShareFUN/)**
- **デモアカウント**：`test`
- **パスワード**：`test`（ログイン画面に自動入力済み・ワンクリックで体験可能）

> ※ GitHub Pages のオンラインデモはすべてブラウザ内のメモリ上で完結します。ファイルが外部サーバーに送信されることはなく、タブを閉じると自動でリセットされます。

---

## 📸 スクリーンショット

<div align="center">
  <img src="./screenshots/Desktop.png" alt="ShareFUN 2.0 デスクトップ画面" width="88%" />
  <br /><br />
  <img src="./screenshots/Relay.png" alt="ShareFUN 2.0 リレー A/B リンク" width="54%" />
  &nbsp;&nbsp;
  <img src="./screenshots/Mobile.png" alt="ShareFUN 2.0 モバイル画面" width="30%" />
</div>

---

## 🚀 ワンライン簡単インストール（不足依存を自動導入）

Go・Node.js・Docker の事前準備は不要です。**macOS（Apple Silicon / Intel）** および **Linux（x86_64）** に対応し、不足している依存関係（`curl` / `unzip` / `coreutils`）を自動インストールした上で、macOS の検疫属性解除とサービス起動まで一括で完了します：

```bash
curl -fsSL https://raw.githubusercontent.com/liruizhe-cn/ShareFUN/main/install.sh | bash
```

**高速ミラー経由（GitHub 接続が不安定な環境向け）：**

```bash
GH_PROXY=https://gh-proxy.com/ curl -fsSL https://gh-proxy.com/https://raw.githubusercontent.com/liruizhe-cn/ShareFUN/main/install.sh | GH_PROXY=https://gh-proxy.com/ bash
```

インストール後、画面に表示されるワンタイムトークンを確認し、`http://127.0.0.1:18090/setup` から管理者アカウントを作成してください。

> ビルド済みパッケージ（`ShareFUN-2.0-Release-Mac.zip` / `ShareFUN-2.0-Release-Linux-x64.zip`）は [Releases ページ](https://github.com/liruizhe-cn/ShareFUN/releases) からも直接ダウンロードできます。

---

## 🎯 3つのコア転送モード

**ゲストは登録・メールアドレス・ログイン一切不要** で安全にファイルをやり取りできます：

| モード | 方向 | 主な用途 | 権限・セキュリティ境界 |
| :--- | :--- | :--- | :--- |
| **Send（送信）** | 自分 → 相手 | ファイル／フォルダをドロップして即座にリンク＆QR生成 | ダウンロードとプレビューのみ。パスコード・有効期限・回数制限・即時失効に対応 |
| **Receive（受信）** | 相手 → 自分 | 常設／一時／ワンタイムの専用受信箱リンクを共有 | **完全ブラインド受信**：送信者は他人のファイルや管理者のファイルを一切閲覧不可 |
| **Relay（中継）** | A → B | 自分のサーバー経由で第三者間の大容量ファイル（例：30GB 映像素材）を中継 | **A/B 権限分離**：A はアップロード専用、B はダウンロード専用。A を一時停止・失効しても B のダウンロードを継続可能。双方向ルームも任意で有効化可能 |

---

## 🛠 主な技術的特徴

- **単一バイナリ・外部依存ゼロ**：純粋な Go (`CGO_ENABLED=0`) 製。SQLite WAL・`tusd/v2` レジューム対応アップロードエンジン・React UI をすべて内包。
- **超大容量ファイルの信頼性**：全経路ストリーミング処理でメモリ消費を抑制。通信断からの再開、HTTP Range ダウンロード、ストリーミング ZIP 圧縮に対応（固定 10GB 制限なし）。
- **外部 CDN ゼロ**：JS・CSS・アイコン・Manrope フォントをすべてローカル同梱。閉域網や低速回線でも高速動作。
- **4言語ネイティブ対応**：簡体字中国語・繁体字中国語・英語・日本語をシームレスに切替可能。
- **マルチユーザー＆強固なセキュリティ**：高エントロピートークン、TOTP 二要素認証、メンバー別容量クォータ、ゴミ箱復元、検証可能なバックアップ（`backup` / `verify-restore`）。
- **モバイル専用設計**：iPhone Safari・Android Chrome・WeChat 内蔵ブラウザの操作性とセーフエリアに最適化。

---

## 🐳 Docker Compose デプロイ

```bash
git clone https://github.com/liruizhe-cn/ShareFUN.git
cd ShareFUN
cp .env.example .env
chmod 600 .env
docker compose up -d --build
```

初回セットアップトークンの確認：

```bash
cat ./data/meta/.setup-token
```

HTTPS リバースプロキシ（Caddy / Nginx）、systemd 化、バックアップ手順は [DEPLOYMENT.md](./DEPLOYMENT.md) を参照してください。

---

## 🔒 セキュリティモデル

- **エンドツーエンド暗号化（E2EE）ではありません**：レジューム・Range ダウンロード・ストリーミング ZIP・プレビュー機能のため、サーバーは平文でファイルを扱います。保存時暗号化が必要な場合はホスト側のディスク暗号化をご利用ください。
- **本番運用の推奨設定**：必ず HTTPS リバースプロキシ配下で運用し、`SHAREFUN_PUBLIC_URL` と `SHAREFUN_TRUSTED_PROXIES` を適切に設定し、管理者アカウントの TOTP 二要素認証を有効化してください。詳細は [SECURITY.md](./SECURITY.md) を参照してください。

---

## 🤝 コントリビューター

- **Calvin** ([@liruizhe-cn](https://github.com/liruizhe-cn)) — プロジェクト創設者・プロダクトオーナー・メンテナー
- **Antigravity** (Google DeepMind) — アーキテクチャ設計・UI/UX・多言語実装・オープンソース公開
- **Codex** (OpenAI) — 共同エンジニアリング・信頼性レビュー・回帰テスト・品質改善

---

## 📄 ライセンスと謝辞

- 本プロジェクトは **[MIT License](./LICENSE)** のもとで公開されています。
- 同梱の **Manrope** フォントは [SIL Open Font License 1.1](./web/public/fonts/LICENSE) に準拠しています。
- レジュームアップロード基盤に [tus / tusd](https://github.com/tus/tusd) を採用しています。
