# PCL 服务器面板（MVP）

基于 Plain Craft Launcher（PCL）二次创作的 Minecraft 服务器管理面板。

**架构**：前后端分离 —— 后端 **Go 守护进程**（启停 / 状态 / 实时日志），前端**网页 + 客户端壳**（WebKit）。

当前为 **MVP 骨架**：守护进程暴露 3 个接口 + SSE 日志流，网页单页含「实例」和「帮助」两块。

## 快速开始

需要 **Go 1.21+**（零第三方依赖，标准库即可）。

```bash
# 1. 准备配置（可选，缺省用默认值）
#    见下方 config.json 说明

# 2. 启动守护进程
go run .                 # 开发
# 或
go build -o pcldaemon.exe .
./pcldaemon.exe          # 生产（-addr 可改监听地址）

# 3. 浏览器打开
#    http://127.0.0.1:8787
```

打开后点「实例」→「启动」，日志随跑随刷。

## API 一览

| 方法 | 路径 | 说明 |
| ---- | ---- | ---- |
| GET  | `/api/status` | 状态：`{status, pid, config}` |
| POST | `/api/start`  | 启动服务器实例 |
| POST | `/api/stop`   | 停止服务器实例 |
| GET  | `/api/logs`   | SSE 实时日志流（先发 `history` 事件） |
| POST | `/api/command` | 发送控制台命令：`{"command":"list"}` |
| GET/POST | `/api/config` | 读取 / 保存实例配置（写回 config.json，仅停止状态） |
| GET/POST | `/api/properties` | 读取 / 保存 server.properties |
| GET  | `/api/instances` | 实例列表（当前单实例） |
| GET  | `/api/versions` | 下载向导版本源（占位，未接入） |

## config.json

放在守护进程运行目录，字段均可选：

```json
{
  "name": "我的 Paper 服",
  "javaPath": "C:\\Program Files\\Java\\jdk-21\\bin\\java.exe",
  "serverDir": "D:\\servers\\paper",
  "jar": "server.jar",
  "jvmArgs": "-XX:+UseG1GC",
  "maxRamMb": 4096,
  "minRamMb": 1024
}
```

- `name`：实例显示名；空则用 jar 名
- `javaPath`：java 可执行文件；空则用 PATH 里的 `java`
- `serverDir`：服务器根目录；空则当前目录
- `jar`：服务端 jar 文件名；默认 `server.jar`
- `jvmArgs`：追加 JVM 参数（插在内存参数和 `-jar` 之间）
- `maxRamMb` / `minRamMb`：内存上限 / 初始值（MiB）

## 客户端壳（WebKit 打包）

前端就是网页，可用系统 WebView 包成客户端：

- **macOS**：WKWebView（WebKit），加载 `http://127.0.0.1:8787`
- **Linux**：WebKitGTK（WebKit），同上
- **Windows**：WebView2（Win10/11 自带，Chromium 内核；WebKit 是 Apple/Linux 的，Windows 用它替代）

## 后续方向（非 MVP）

- 下载向导（服务端类型 + 版本 → 自动装 jar）
- 多实例管理（instance 集合，CRUD + 启停 + 切换）
- 备份（Cron + 保留策略）
- 进程优雅停止（stdin `stop` 命令 + 超时强杀）
