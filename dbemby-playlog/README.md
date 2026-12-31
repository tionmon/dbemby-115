# dbemby-playlog（MPV 播放记录同步客户端）

配合 `dbemby-115` 主服务的轻量 Windows MPV 播放进度对齐与自动断点续播插件（`v0.4`）。

> 注：服务端接收、分页历史展示、SSE 实时推送与 5 字段 Cron 自动清理已完全集成至主服务 [`dbemby-115`](../dbemby-115/)（默认 `:11513`）；本目录保留 MPV Lua 脚本、无黑窗 Windows 上报助手 `playlog-flush` 以及历史独立模块源码与单测。

## 核心设计（解决「快进后瞬关」与高负载卡顿）

1. **低开销 2Hz 门控采样**：缓存 `pause` / `paused-for-cache` 本地标志，移除 `percent-pos` 常驻观察，将 Lua/IPC 回调降低约 97%，且暂停与缓冲期间不虚增观看时长。
2. **原子写盘 + 无黑窗单实例守护**：每条事件先写 `.tmp` 再 `os.rename` 为 `.json` 落入 `%LOCALAPPDATA%\dbemby-playlog\outbox\`；无窗二进制 `playlog-flush.exe`（`-H=windowsgui`）通过 Windows Named Mutex 防止并发扫盘双发，单批 150 条对应服务端单事务入库。
3. **退出瞬发与断网自愈**：仅在 MPV 真正 `shutdown` 时用同步 `detach=true` 唤醒脱离进程，切集保持非阻塞；断网时按 `10s → 60s` 指数退避并在本地保留队列，仅对 `400/422` 隔离毒丸文件，绝不误删日志。
4. **自动断点续播保护**：启动时 1.5s 快速查询续播点，自动校验多 P `pickCode` 防串集，若网络慢返回时用户已观看超过 8 秒则仅 OSD 提示而不强行回跳。

## 编译与安装

```powershell
# 1. 编译无黑窗 Windows 上报助手
$env:CGO_ENABLED="0"; $env:GOOS="windows"; $env:GOARCH="amd64"
go build -trimpath -ldflags="-H=windowsgui -s -w" -o dist/playlog-flush.exe ./cmd/playlog-flush
```

2. 将以下文件放入你的 MPV 配置目录（`<MPV_DIR>\portable_config\`）：
   - `client/dbemby-playlog.lua` → `<MPV_DIR>\portable_config\scripts\dbemby-playlog\main.lua`
   - `dist/playlog-flush.exe` → `<MPV_DIR>\portable_config\scripts\dbemby-playlog\playlog-flush.exe`
   - `client/dbemby-playlog.conf` → `<MPV_DIR>\portable_config\script-opts\dbemby-playlog.conf`（将其中的 `server_url` 改为你的 `dbemby-115` 地址，如 `http://192.168.1.x:11513`）

## 卸载

直接删除上述 `scripts\dbemby-playlog\` 目录与 `script-opts\dbemby-playlog.conf` 即可无痕卸载。
