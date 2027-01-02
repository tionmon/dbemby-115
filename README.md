# dbemby-115

超轻量、低内存、高性能的 **Go 单二进制 115 网盘推送 + PickCode 直转 302 极速起播网关 + Emby 极速 STRM 并发入库 + JavDB 浏览器油猴助手 + MPV 播放记录同步套件**（`v0.1.0`）。

无需依赖 WebDAV 与重型 Docker 容器，单进程常驻内存仅 **~15–20 MB**，提供从 JavDB 沉浸浏览、多站磁力聚合、一键 115 离线整理入库，到本地 MPV / PotPlayer / VLC 毫秒级 302 直链起播与断点续播的完整闭环。

---

## 仓库结构

| 目录 | 说明 | 文档 |
|---|---|---|
| [`dbemby-115/`](dbemby-115/) | Go 单二进制核心服务端：115 Cookie 驱动、直落推送队列与慢速挂起、PickCode 302 网关、媒体库画廊/分组/元数据合并、DMM 预告片库与流式代理、4 站磁力聚合、中文字幕搜索直传、标题翻译、播放记录与 WebUI 控制台 | [dbemby-115/README.md](dbemby-115/README.md) |
| [`javdb-helper/`](javdb-helper/) | JavDB 油猴脚本（`v0.1.0`）：沉浸海报墙模式、卡片布局定制、封面高清悬浮预览、已入库秒播、多站磁力聚合、自定义多规则磁力择优、详情页/预告片全流程预热、一键 115+MPV+Emby 并发入库、标题/划词翻译、演员百科与跨设备收藏/屏蔽、外挂字幕 115 直传 | [javdb-helper/README.md](javdb-helper/README.md) |
| [`dbemby-playlog/`](dbemby-playlog/) | 本地 Windows MPV 播放记录同步客户端（`dbemby-playlog.lua` + 无黑窗单实例锁 `playlog-flush.exe`），支持快进瞬关零丢失与自动断点续播 | [dbemby-playlog/README.md](dbemby-playlog/README.md) |

---

## 核心特性一览

### 1. 服务端 `dbemby-115`（Go 单二进制 + SQLite WAL 读写分离）
- **低内存高性能**：`CGO_ENABLED=0` 零依赖静态二进制，SQLite WAL 独立并发读池 + 串行写池，内存 `O(1)` 索引与热路径彻底脱锁；`/admin` 与油猴脚本预压缩 gzip + `ETag`/`304`，全站大 JSON 响应自动池化 gzip。
- **PickCode 极速 302 起播**：直接按 `pick_code` 与播放器 `User-Agent` 换取 115 CDN 直链（支持 `c=1` Cookie 锁直链透明 206 流式代理），支持多 P `.m3u` 播放列表与 `70005` 失效自动剪枝。
- **服务端串行推送队列 + 慢速自动挂起**：直落目标目录 `/<root>/<首字母>/<番号>/`、深层子目录自动上提、按阈值清理小文件、VR 同集择优去重（`8K > 4K > 2D`）、超时自动挂起与低频后台续查，关闭浏览器或电脑也可继续完成。
- **现代 WebUI 控制台（`/admin`）**：提供「概览」「媒体库画廊（直链封面/年份/演员/标签/自定义分组/NSFW 开关/手动指定 DMM）」「播放记录（实时 SSE/分页/5 字段 Cron 自动清理）」「推送队列（在线换链重推）」「媒体索引」「预告片库」「系统与账号（防互踢冷门通道扫码登录/手动导入 Cookie）」七大板块。
- **安全与稳定**：可信来源 CORS/CSRF 校验、管理接口 Bearer Token 鉴权、未入库 `/p/` 防探测、SSRF 重定向校验、SSE 与长轮询毫秒级优雅关停。

### 2. 油猴脚本 `javdb-helper`（`v0.1.0`）
- **全屏沉浸海报墙 + 悬浮控制条**：打破原生排版约束，纯海报高密度浏览，右侧常驻液态玻璃翻页胶囊（单击展开收起工具栏、双击一键切换沉浸模式），支持可折叠 `#tags` / 演员筛选栏。
- **极速交互体验**：`getConfig()` 内存缓存、`IntersectionObserver` 视口渐进升清封面、GPU `translate3d` + `rAF` 零回流悬浮大图预览、前台单连接长轮询跨标签页广播。
- **全能工作流**：已入库右上角勋章与秒播、2D / VR 独立播放器协议跳转、多窗口开关、详情页默认 4 站稳定磁力聚合、Google / OpenAI 标题与划词翻译、演员百科弹窗与跨设备收藏/屏蔽、迅雷/SubtitleCat 外挂字幕搜索与一键上传 115。

### 3. 本地 MPV 播放记录与协议助手
- `dbemby-playlog/client/dbemby-playlog.lua`（`v0.4`）+ `playlog-flush.exe`：2Hz 门控采样降低 97% IPC、`.tmp -> rename` 原子写盘、Windows 命名互斥锁防并发双发、秒关同步脱离进程不丢进度、断网指数退避与打开自动断点续播。
- `dbemby-115/cmd/mpv-url-launcher`：轻量 Windows `mpv://` 协议启动器，支持多窗口/单窗口复用与参数安全校验。

---

## 快速开始

### 1. 编译与启动服务端（Linux amd64）

```powershell
cd dbemby-115
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"
go build -trimpath -ldflags="-s -w" -o dist/dbemby-115-linux-amd64 ./cmd/dbemby-115
```

上传至局域网服务器运行（默认监听 `:11513`），打开 `http://<你的服务器IP>:11513/admin` 完成 115 扫码或 Cookie 登录。

### 2. 一键安装 / 更新油猴脚本

服务启动后，在已安装 Tampermonkey 的浏览器直接访问：

```text
http://<你的服务器IP>:11513/javdb-helper.user.js
```

点击安装后，在 JavDB 任意页面右下角设置中填入你的服务地址与 API Token 即可使用。

### 3. 编译并启用 Windows MPV 播放记录插件（可选）

```powershell
cd dbemby-playlog
$env:CGO_ENABLED="0"; $env:GOOS="windows"; $env:GOARCH="amd64"
go build -trimpath -ldflags="-H=windowsgui -s -w" -o dist/playlog-flush.exe ./cmd/playlog-flush
```

将 `dbemby-playlog/client/dbemby-playlog.lua`（重命名为 `main.lua`）与 `dist/playlog-flush.exe` 放入 `<MPV_DIR>\portable_config\scripts\dbemby-playlog\`，并复制 `dbemby-playlog.conf` 到 `<MPV_DIR>\portable_config\script-opts\` 修改其中的 `server_url` 即可。

---

## 本地测试

```powershell
# Go 服务端全量测试
cd dbemby-115
go vet ./...
go test -count=1 ./...

# MPV 播放记录模块测试
cd ..\dbemby-playlog
go vet ./...
go test -count=1 ./...

# 油猴脚本语法与纯逻辑测试
cd ..\javdb-helper
node --check javdb-helper.user.js
node test-logic.mjs
```

---

## 免责声明与安全说明

- 本仓库**不包含**任何个人 Cookie、API Token、OpenAI 密钥、数据库文件或第三方脚本源码。
- 所有凭证与配置均由用户在本地自托管环境中自行配置并存储于本地 SQLite / 浏览器 Tampermonkey 存储中。
- 项目仅用于个人自建媒体库管理与技术学习研究，请遵守当地法律法规及第三方服务条款。
