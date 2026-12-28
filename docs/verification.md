# 验证记录

2026-12-16 · Go 1.27.3 · MyGo v0.10.0 · MCP Go SDK v1.9.1 · 本地开发构建

## 平台和边界

| 范围 | 已验证 | 未覆盖 |
| --- | --- | --- |
| Windows amd64 | 单元、回环、竞态、MyGo 窗口、打包、ZIP 内容校验、解压启动与退出 | 安装器、代码签名 |
| Linux amd64 | Ubuntu 24.04.5 LTS 桌面运行，GTK / WebKitGTK，真实 MyGo 窗口、竞态、PTY 收发和挂断 | 物理 USB 串口 |
| macOS arm64 | 交叉构建 | 原生桌面运行、签名与公证 |
| Windows 串口 | DCB 参数、错误码、内核管道异步双向 I/O，读写同时挂起后取消，竞态检测重复 50 次 | USB 拔插、驱动兼容性、控制线电平 |
| J-Link 直连 | Windows x64 和 x86 模拟底层接口，独立进程收发及错误传递 | 真实 J-Link 通信库、探针、目标板和 Keil 调试占用 |
| SEGGER RTT | 真实 OpenOCD 加载、缓存修复、探针缺失错误，三类探针 × SWD / JTAG 配置解析。子进程和回环模拟暂停、复位、异常退出 | J-Link、ST-Link、CMSIS-DAP 与目标板实测 |
| MCP | Python 标准库与 Go SDK 客户端，独立 stdio、Windows 命名管道、Linux Unix 套接字、权限撤销 | 云端 AI 服务和实际板卡 |

Linux 云桌面显示 `1280 × 693` 窗口，普通构建退出码为 0。WebKitGTK 启动时报告接管信号 10，虚拟显示器缺少 DRI3 加速。单次设置 `LIBGL_ALWAYS_SOFTWARE=1` 后图形驱动警告消失。程序不改写用户的渲染和信号配置。

Windows 串口按 [DCB](https://learn.microsoft.com/en-us/windows/win32/api/winbase/ns-winbase-dcb) 与 [COMMTIMEOUTS](https://learn.microsoft.com/en-us/windows/win32/api/winbase/ns-winbase-commtimeouts) 配置，调用 [CancelIoEx](https://learn.microsoft.com/en-us/windows/win32/api/ioapiset/nf-ioapiset-cancelioex) 后等待在途请求完成。内置 OpenOCD 仅用于 Windows amd64，来源与哈希见 [第三方清单](../THIRD_PARTY_NOTICES.txt)。

## 桌面回归

Windows WebView2 与 Linux WebKitGTK 均通过 `TestDesktop`。启动时使用独立配置，硬件输入由 TCP 回环和本地文件提供。

| 场景 | 检查结果 |
| --- | --- |
| 三栏与窄窗 | 900 × 600 下切换连接栏和快照栏，拉宽恢复双栏。按键调宽后读取已保存值，回车还原 |
| 文字缩放 | 默认、125%、150%、200%。第 121 行在终端和快照里完整可见，搜索框和发送栏可用 |
| 回看 | 滚至第 90 行后切换 HEX，保留阅读位置。F3 跨页跳转，Enter 打开匹配行上下文 |
| 持续刷新 | 先收 951 行，再按 100 ms 间隔发送 40 批，每批 9,216 字节。切换面板、ASCII / HEX、暂停与恢复后，末行 12,471。保留 10,000 行，淘汰 2,471 行，界面 400 行，丢弃 0 字节 |
| 离线示例 | 内嵌和外部 `uart-fault.txt` 均经文件解析器。新会话第 121 行命中 `HardFault`，快照 131 行，内嵌来源标注“示例” |

另在 Linux 隔离显示器上发送真实指针事件，检查分隔条两端抓取、移动中反向、Esc 撤销、松手保存和双击还原。独立 GTK 配置开启高对比度并关闭动画，确认 MyGo 上报两项偏好，面板立即收放。

## MCP 回归

Windows 和 Linux 均运行[独立客户端](../examples/mcp_harness.py)。客户端启动单独的进程，完成协议协商、工具发现、回环收发和文件核对。Linux 另在移除 `DISPLAY` 和 `WAYLAND_DISPLAY` 的环境中运行。

Windows 另用 Codex CLI `0.178.0-alpha.5` 的本地 app-server 在隔离配置下调用工具。独立模式发现 29 个工具，读到示例第 121 行。桌面以 `--mcp=control` 启动，客户端经 `mcp --attach` 发现 31 个工具。发送 7 字节 `probe\r\n`，回环接收 6,458 字节，丢失 0 字节。第 122 行捕获 HardFault，窗口显示 Hex，导出 JSON 共 131 行。

| 场景 | 检查结果 |
| --- | --- |
| 独立进程 | 完全控制 29 个工具，只读 13 个。关闭标准输入后退出 |
| 本地证据 | `get_evidence` 与快照触发行号一致，保留链路元数据、PC 和 CFSR。长日志按 128 KiB 截取并标注省略行数 |
| 桌面接管 | `mcp --attach` 复用窗口连接。读取和切换视图、打开快照、修改显示偏好、收发 TCP、修改重连策略。切回只读后旧客户端失效，停止共享后设备仍在线 |
| 命令回包 | 注入旧 READY，按发送前的游标匹配新响应。覆盖未换行尾部、UTF-8 分包、跨行 Hex、断连前最后一帧、写入超时不重发 |
| 故障与录制 | 示例前加入 4 行。第 125 行触发 HardFault，核对 131 行、链路元数据、原始字节、JSON 导出与回放。此次输入 6,485 字节，SHA-256 为 `6a748a99d07ad14316dc7e09f9dc53637652494b8b7b18c7cfe6dab75e07e0b9` |
| 设备错误 | Linux PTY 921600 波特率收发、无控制线 `ENOTTY(25)`、挂断 `PORT_CLOSED/SERIAL_CODE(10)`。模拟控制线部分写入。回环 RTT Socket、TCP 客户端和重新监听，检查 `EADDRINUSE` 和 `ECONNREFUSED` |
| 文件边界 | 拒绝路径穿越、已存在的输出文件、未确认替换的日志缓冲区。大快照分页后行号连续 |

## 一分钟持续收流

`TestSustainedCapture` 每 100 ms 发送 9,216 字节，每行 32 字节，等效 921600 baud、8N1 的 UART 有效载荷。TCP 本机回环，原始录制开启，第 20–40 秒停止取 UI 帧，同时用 MCP 共用的 `WaitForLog` 等待第 86,401 行。两平台结果一致。

| 指标 | Windows amd64 | Linux amd64 |
| --- | ---: | ---: |
| 接收与落盘字节 | 5,529,600 | 5,529,600 |
| 解析 / 录制丢失字节 | 0 / 0 | 0 / 0 |
| 总行数 / 淘汰 / 保留 | 172,800 / 162,800 / 10,000 | 172,800 / 162,800 / 10,000 |
| 触发行 / 窗口 | 86,401 / 100 + 1 + 30 | 86,401 / 100 + 1 + 30 |

原始文件和发送流的 SHA-256 均为 `c06f70ee96d2b4a646233e0af74ad491258895aed9d6ff1c541ce4c2b3d32029`。该项测量 Go 引擎与录制路径，未经过 UART 驱动或屏幕绘制。

`BenchmarkFrameAndCapture` 在 Windows amd64、Ryzen 7 9850X3D 上使用每批 100 行、每行 29 字节的 ASCII 数据，默认规则，无命中。三轮微基准见下表。结果仅覆盖分帧、构造日志行、写环与规则检测。

| 版本 | 三次吞吐量（MB/s） |
| --- | --- |
| 修改前 | 10.79 / 11.16 / 11.57 |
| 当前 | 82.82 / 106.00 / 106.19 |

## 复测

```sh
go mod verify
go test -count=1 ./...
go vet -tags 'desktoptest,soak' ./...
go test -race -count=1 ./...
go test -tags desktoptest -run '^TestDesktop$' -count=1 -timeout 110s -v ./internal/e2e
go test -tags soak -run TestSustainedCapture -count=1 -timeout 100s -v ./internal/engine
go test -run '^$' -bench BenchmarkFrameAndCapture -benchmem -count=3 ./internal/stream
go test -run '^$' -fuzz FuzzFramerRoundTrip -fuzztime 40s -parallel 4 ./internal/stream
```

竞态检测需要本机 C 工具链。桌面测试需要图形会话，使用独立用户配置、回环端口和测试专用 `e2e` 构建标签。检查 28 档波特率及自定义值、缺失端口、发送历史、中文分包、Hex / CRLF、151 行示例和 131 行快照、暂停后追帧、正则错误恢复、F3 跨页定位、900 × 600 布局、快照导出按钮与 EOF。截图位于 `.cache`。发布脚本不编入测试绑定。

Windows PowerShell 5.1 运行 `.\scripts\verify.ps1`。脚本校验路径、参数、脚本语法、后端哈希和 ZIP 内容，复制源码到新的临时目录执行测试与 Windows 打包。检测到 Python 后运行 MCP 回环示例，最后打印验证目录。

```text
通用路径扫描: PASS
凭据与测试残留扫描: PASS
README/脚本参数一致性: PASS
PowerShell 解析: PASS
非法输入边界: PASS
全新目录 dry-run: PASS
交付结论: ALLOWED
```

| 约束 | 实现 |
| --- | --- |
| 读取不等磁盘、UI、MCP 客户端 | `internal/engine/engine.go`、`recorder.go`。解析 256 块，录制 128 块，每块最多 32 KiB |
| 有界缓冲与上下文 | `internal/stream/stream.go`。日志 10,000 行 / 16 MiB 估算成本，快照、队列和 UI 分别限量 |
| 重连、超时、错误原文与复位 | `internal/transport`、`internal/engine/engine.go` |
| 批量取帧、搜索、离线日志 | `internal/engine/search.go`、`import.go`、`frontend/terminal.js` |
| 桌面入口、终端操作与联合记录 | `internal/app/run.go`、`internal/app/terminal.go`、`internal/timeline` |
| 配置白名单、本地证据 | `internal/workspace`、`internal/app/settings.go`、`internal/harness/evidence.go` |
| MCP 入口、权限、设备握手与回包游标 | `internal/app/cli.go`、`internal/app/control.go`、`internal/harness`、`internal/engine/wait.go` |
| 构建版本、参数及产物 | `go.mod`、`mygo.json`、`scripts/build.ps1`、`scripts/verify.ps1` |
