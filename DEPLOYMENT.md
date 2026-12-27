# ShareFUN 2.0 部署与切换

## 独立部署与平滑切换

为 ShareFUN 准备独立数据目录和新域名。示例默认监听 `127.0.0.1:18090`，不与宿主机其他 Web 服务共用数据库或存储目录。

先用非敏感样本走一遍你的公网路径：手机上传、短暂断网后恢复、电脑下载比对、撤销 A 链接后再次从 B 链接获取。验证通过后再切入正式使用。

## Mac 本机持久运行

完整解压 Mac 包，打开「启动并保留数据.command」。首次在新的终端窗口读取一次性令牌，在本机网页创建管理员。

```bash
cat "$HOME/Library/Application Support/ShareFUN/data/meta/.setup-token"
```

数据固定保存在 ~/Library/Application Support/ShareFUN/data，和临时预览相互隔离。按 Control+C 正常停止。若异常退出留下 .launcher 空目录，先确认服务进程已停止，再用 rmdir 移除该空目录。请勿删除 meta 或密钥。

默认 http://127.0.0.1:18090 只供本机。若使用同机 HTTPS 反向代理，先将独立域名代理到此端口，再从解压目录执行下方命令并换成自己的域名。保持终端运行，关机或休眠会中断服务。临时预览绝不可对外转发。

```bash
SHAREFUN_PUBLIC_URL=https://share.example.com bash ./启动并保留数据.command
```

## Linux x86_64 常驻服务

以下为全新安装，使用 systemd 和独立服务账户。在 Linux 包根目录执行。若相同路径、账户或端口已存在，先核对归属。升级前保留原程序、配置和完整数据备份，禁止直接覆盖原有环境文件。

```bash
sha256sum -c SHA256SUMS
sudo useradd --system --user-group --home-dir /var/lib/sharefun --shell /usr/sbin/nologin sharefun
sudo install -d -m 700 -o sharefun -g sharefun /var/lib/sharefun
sudo install -D -m 755 bin/sharefun /opt/sharefun/bin/sharefun
sudo install -d /opt/sharefun/deploy
sudo install -m 755 deploy/*.sh /opt/sharefun/deploy/
sudo install -m 600 deploy/sharefun.env.example /etc/sharefun.env
sudo install -m 644 deploy/sharefun.service /etc/systemd/system/sharefun.service
sudoedit /etc/sharefun.env
```

将 SHAREFUN_PUBLIC_URL 改成实际的 https 域名，别带子路径。二进制从进程环境读取配置，此处由 systemd 注入。示例并发上传为 4，磁盘保留 10 GiB，水位上限 92%。若主机空间较小，请结合实际预留量调整。200 GiB 单文件设置只是配置上限。

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now sharefun
/opt/sharefun/bin/sharefun healthcheck
sudo cat /var/lib/sharefun/meta/.setup-token
```

反向代理二选一。将 deploy/Caddyfile 的站点段合并到现有配置，或按 deploy/nginx.sharefun.conf 配置 TLS 证书和域名。不要覆盖其他站点。先用 caddy validate 或 nginx -t 检查，再重载对应代理。网关须支持长连接、PATCH、Range、SSE、流式上传和下载。只信任真实代理来源，若走额外代理需单独核对转发协议和客户端地址。避免把链接路径、查询参数和令牌记入日志，另查网关错误日志与保留期。

在新域名 /setup 输入令牌并创建管理员。首次完成前，未指定固定令牌的实例每次启动会重新生成令牌。不要把令牌发送给访客。开启两步验证并离线保存恢复信息。排错可查看 systemctl status sharefun 和 journalctl -u sharefun，不要公开粘贴含敏感信息的日志。

## 可选容器部署

使用源码包。复制 .env.example 为 .env，权限设为 600，配置外部域名、专用宿主数据目录和反代地址。为数据目录设置与容器一致的 UID 和 GID，默认 10001。将可信代理收窄到实际 Docker 网关地址。运行 docker compose up -d --build，再用 docker compose ps 检查。令牌位于宿主数据目录的 meta/.setup-token。不要和二进制服务使用同一端口或数据目录。

## 备份、恢复与回退

完整备份包含实例密钥、数据库和已落盘内容。将其加密保存在独立位置，防止同时丢失。metadata 脚本只备份元数据和密钥。大库建议暂停写入并停服后全量备份，在线脚本的清理暂停时间为一小时。不要并发启动多次备份。

以下 Linux 示例使用新的备份与恢复目录，保持原实例不变。将时间戳替换为备份输出的实际目录名。

```bash
cd /opt/sharefun
sudo install -d -m 700 -o sharefun -g sharefun /var/backups/sharefun
sudo -u sharefun env SHAREFUN_DATA_DIR=/var/lib/sharefun ./deploy/backup-full.sh /var/backups/sharefun
sudo install -d -m 700 -o sharefun -g sharefun /var/lib/sharefun-restore
sudo -u sharefun ./deploy/restore.sh /var/backups/sharefun/sharefun-full-YYYYMMDDTHHMMSSZ /var/lib/sharefun-restore
```

Mac 包也含脚本，用 SHAREFUN_BIN 指向对应架构的持久版二进制，SHAREFUN_DATA_DIR 指向完整数据路径。恢复只接受全量备份和新目录或空目录，校验后注销旧会话与未使用邀请。确认文件可用后再停服切换数据目录，同步 systemd 可写路径。密钥损坏、目录挂载异常或缺失时停止，找回与该数据库匹配的 .instance.key，切勿生成另一把替换。
