# dbemby-115

超轻量、低内存、高性能的 **Go 单二进制 115 网盘推送 + PickCode 直转 302 播放网关**，旨在完全替代 `115lite` Docker 与独立的 `javdb-play` 服务。

## 核心特性
- **低内存高性能**：纯 Go 静态单二进制（`CGO_ENABLED=0` + `modernc.org/sqlite` WAL + 内存 O(1) 索引），配 `GOMEMLIMIT=48MiB` 常驻内存仅 **~15–25 MB**。
- **彻底去除 WebDAV 依赖**：按 `pick_code` + 透传播放器 `User-Agent` 直接向 115 换取 302 CDN 直链（支持 `DownloadWithUA` + Android API 自动兜底 + `c=1` Cookie 锁直链自动 206 流式代理），**彻底消除 WebDAV 30 秒目录缓存 404 问题**。
- **防互踢独立通道扫码登录**：内置 `/admin` 控制台支持 `tv` / `qandroid` / `alipaymini` / `wechatmini` 等冷门端扫码登录（与你日常网页/手机端隔离不互踢），凭据持久化至 SQLite，也支持手动导入 Cookie。
- **全局令牌桶防风控限流**：所有 115 API 调用统一经 `rate.Limiter`（默认 2.5 QPS / Burst 4）与 `singleflight` 去重。
- **服务端串行推送队列 + 慢速挂起 + SSE**：`POST /api/push` 与 `GET /api/jobs/stream`（SSE）支持直落归档、深层子目录上提、严格 `< 阈值` 删杂项、多 P CD1/CD2、15 秒慢速自动挂起与 20 秒低频续查——关浏览器甚至关电脑都能继续完成。
- **内置三步 DMM / FANZA 预告片数据库与视频代理**：SQLite WAL 持久化 `trailer_prefixes`（内置 50+ 实测厂牌前缀 + 生僻新厂牌自动学习）与 `trailer_items`（永久 `code → content_id` + 15 分钟热缓存 + `singleflight` 去重），热命中 `< 3ms`；支持可选上游代理与防 SSRF 的 `/api/trailer/video` Range+CORS 视频流代理。
- **动态运行时设置与一键更新油猴脚本**：`/admin` 控制台支持热修改归档根目录、小文件阈值、挂起/轮询间隔、DMM 代理、控制台默认播放器协议（`mpv` / `mpv-handler` / `potplayer` / `vlc`），并内置 `/javdb-helper.user.js` 托管入口一键唤起 Tampermonkey 安装/更新。
- **全套安全护栏**：`POST /api/upsert`、`POST /api/sync`、`GET/PUT /api/settings` 等写/管理接口统一要求 Bearer Token 鉴权；302 播放遇到 115 明确删除（`70005` 等）自动清理脏索引；失败离线任务自动清理任务记录。
- **100% 兼容 `JavDB 助手 v1.0.0`（及旧版 MCP 兼容层）**：内置 `/api/push`、`/api/jobs`、`/api/trailer`、`/api/lookup`、`/p/{pickcode}/{filename}`、`/m3u/{code}.m3u` 与 `/mcp-server`。
- **面向未来 Open API 解耦**：底层全部面向 `drive.DriveClient` 接口编程，后续可零改动插入 `OpenAPIClient`。

## 编译与部署

```powershell
# Windows 本机一键交叉编译 Linux amd64 静态二进制
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"
go build -trimpath -ldflags="-s -w" -o dist/dbemby-115-linux-amd64 ./cmd/dbemby-115
```

### 常用环境变量
- `DBEMBY_HOST`：监听地址（默认 `0.0.0.0`）
- `DBEMBY_PORT`：监听端口（默认 `11513`）
- `DBEMBY_DATA_DIR`：数据目录（默认 `/opt/dbemby-115/data`）
- `DBEMBY_DB_PATH`：SQLite 路径（默认 `$DBEMBY_DATA_DIR/media.db`）
- `DBEMBY_ROOT`：115 整理根目录（默认 `nsfw/dbemby`）
- `DBEMBY_API_TOKEN`：管理接口与 `/mcp-server` 的 Bearer Token（未设时首次自动生成并存入 SQLite）
- `DBEMBY_QPS` / `DBEMBY_BURST`：全局 115 API 限流（默认 `2.5` / `4`）
- `DBEMBY_MIN_SIZE_MB`：过滤小文件阈值（默认 `1024`）
- `DBEMBY_SUSPEND_AFTER_SEC` / `DBEMBY_SUSPEND_POLL_SEC`：慢速挂起与后台轮询间隔（默认 `15` / `20`）
