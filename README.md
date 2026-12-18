# wirepeek

串口、SEGGER RTT、Raw TCP 调试终端。Go 处理接收、分帧和故障捕获，[MyGo](https://github.com/egoist/mygo) 显示实时日志、搜索结果和快照。

外部 AI 和自动化脚本可通过 [MCP](docs/mcp.md) 直接操作终端，连接设备、发送命令、等待回包、核对故障窗口并导出证据。

## 快速上手

Windows 解压 `wirepeek-windows-amd64.zip` 后运行 `wirepeek.exe`。源码构建见下文。

**无设备试用**　在空白终端点击“打开示例”。程序在本机读取[模拟串口日志](examples/uart-fault.txt)。首次启动时，第 121 行触发 `HardFault`。右侧显示前 100 行、触发行和后 30 行。点击展开按钮，对照 `CFSR`、`BFAR` 与栈记录。`Esc` 返回日志。打开自己的文件可按 `Ctrl+O` 或将文件拖入窗口。

**连接设备**　选择链路并填写参数，按 `Ctrl+Enter`。可用“保存方案”保留连接与发送格式，载入时不会自动连接。

| 链路 | 操作 |
| --- | --- |
| 串口 | 选择检测到的端口或手动输入。波特率默认 115200，提供 28 档预设和 1–12000000 自定义值。设置 5–8 数据位、校验和停止位。在线修改 DTR / RTS 后点击“应用”。实际支持范围取决于驱动。 |
| TCP 客户端 | 输入 `host:port` 或 `[IPv6]:port`。拒绝、超时、复位和 EOF 均显示在终端上方，展开查看系统原文。 |
| TCP 服务端 | 输入 `bind_addr:port`，本机测试可用 `127.0.0.1:9000`。`LISTENING` 等待客户端，`CONNECTED` 可收发。单客户端正常关闭后立即重新监听。异常断开仍按重连间隔等待。 |
| RTT | 选择探针、外部配置或已有 RTT TCP 服务。托管后端需要空闲的 `127.0.0.1:端口`、覆盖 RTT 控制块的 RAM 起址和长度、通道号。 |

**串口身份**　Windows、Linux 桌面端可显示适配器、序列号尾号和接口。Linux 从 `/dev` 目录列出端口，再从 sysfs 读取可用描述。MCP `list_ports` 只列名称。刷新不会试开设备。候选列表不能确认占用或权限，缺失的自定义路径可手动输入。

选择有唯一身份的设备后，可勾选“绑定串口身份”并保存方案。连接和重试前会核对 USB 型号、完整序列号与接口，换板、换 PID 或身份不明确时停止。换端口后需要手动选定原设备。方案保留身份摘要，无法用它鉴定硬件真伪。未绑定时仅按指定路径打开。

**让出给烧录器**　点击后等待释放成功，再启动烧录。WirePeek 停止本次重连并保留录制。烧录完成后刷新、选择原设备，已绑定时点击“恢复监听”，未绑定时手动核对后点击“连接”。恢复不发探测字节，打开串口本身仍可能改变 DTR / RTS。界面用主机时间标记让出至恢复的未观测区间，以及首批成功进入解析队列的数据到达时间。

断线重连默认关闭，开启后间隔默认 1500 ms。重试期间显示 `DISCONNECTED` 和倒计时，可随时停止。TCP 保活默认空闲 15 秒后探测，接收空闲超时默认关闭。两项均可设为 0 关闭。

## MCP 自动化

- **无人值守**　让客户端通过标准输入输出启动 `wirepeek mcp`。每个进程独占一套终端，默认允许控制。加 `--read-only --example` 可先只读试用内置日志。
- **操作当前窗口**　点击标题栏 **MCP**，选择“只读”或“完全控制”，开启共享并复制客户端配置。客户端运行 `wirepeek mcp --attach`，直接复用当前连接。停止共享会断开客户端，保留设备连接。
- **本机权限**　桌面默认关闭共享。开启后允许当前系统账户下的应用接入，一次一个。完全控制可发送字节、切换 DTR / RTS、改变连接和持久设置。只向可信客户端开放。

Windows 解压目录内运行下列命令即可验证完整回环。仅需 Python 3.9+ 标准库。输出 `PASS`、接收字节数、校验值和证据目录。

```powershell
python .\examples\mcp_harness.py --wirepeek .\wirepeek.exe
```

[客户端配置与工具参数](docs/mcp.md) · [可运行的 Harness](examples/mcp_harness.py)

## 工作区

- **显示**　新配置默认跟随系统。按 `Ctrl+,` 选择外观、终端字号、时间戳与自动换行。工具栏的日月按钮可直接切到固定的浅色或深色。
- **面板**　拖动分隔条调整宽度，松手保存，拖动中按 `Esc` 撤销。双击还原。窗口较窄时只展开一侧，拉宽后恢复。
- **回看**　上滚或选取文本暂停显示。调整面板宽度、切换 ASCII / HEX 后保留阅读位置。大字号下，时间戳会按可用宽度移至正文上方。

## 收发与追踪

- **接收**　ASCII 视图按 UTF-8 解码。Hex 保留全部原始字节，包括 CR 和 LF。无换行的尾部实时预览，连续长行每 4096 字节以内拆分，以 `↪` 标出。
- **发送**　文本和 Hex 使用独立于接收视图的编码选择。可追加 LF、CRLF，或选 Raw 原样发送。`00 FF 41` 配合 Hex + Raw 发送三个字节。点击发送栏的字节数可离线预览最终字节，包含行尾。例如 `status` 配合 CRLF 显示 `73 74 61 74 75 73 0D 0A`。仅预览不会发送或加入历史。历史保留最近 100 条及其格式。
- **搜索**　只检索保留的缓冲区，显示已查行数与已淘汰行数。未换行尾部和被淘汰的文件内容不参与搜索。支持大小写、Go 正则和完整 Hex 字节。点击结果行号查看上下文。高亮每行一条，最多 16 条，关键词忽略大小写，正则用 `/ADC[0-9]+/`。
- **录制**　选择新文件，逐字节保存接收流，已有文件不覆盖。断开并停止录制后可重新打开。原始文件不含接收时间，回看时不补写时间戳。跨连接或目标复位的录制会同时生成 `文件名.wpidx`。复制或改名时请保留这一对文件。丢失索引后，回放会把各段当成连续数据，可能误报故障。
- **过载**　缓冲区最多 10,000 行或 16 MiB 估算记录大小，先到者淘汰。实时页最多 400 行或 256 KiB 文本与 Hex。Go 每 100 ms 汇总增量。解析队列满时标明缺口，录制队列满时停止录制并报告 `RAW_QUEUE_FULL`。暂停显示不影响接收、录制和捕获。

## SEGGER RTT

目标固件需已初始化 SEGGER RTT。Windows amd64 随附 [xPack OpenOCD](https://github.com/xpack-dev-tools/openocd-xpack/releases/tag/v0.12.0-6)，首次使用提取到用户缓存目录。探针仍需可用的 USB 驱动。

- **Cortex-M**　配置 J-Link、ST-Link 或 CMSIS-DAP，选择 SWD / JTAG、速度和可选的探针序列号。依次查找 `WIREPEEK_OPENOCD`、内置副本、程序同目录和 `PATH`。
- **外部 OpenOCD 配置**　指定程序及探针、目标芯片的 `.cfg` 文件。托管进程只使用回环地址，启动等待上限 10 秒。
- **已有 RTT TCP 服务**　连接外部后端提供的原始 TCP 端口。芯片、探针和通道由外部服务设置。

`CONNECTED` 表示 RTT 数据链路可用。托管进程的诊断单独显示。`Target halted` 保留当前窗口，明确的复位诊断结束旧窗口。纯 TCP 字节流不提供探针状态。

## 故障快照

内置 `HardFault`、`Kernel panic`、`assert failed`、`Guru Meditation`、`Watchdog`，忽略大小写。可按 `名称 | Go 正则表达式` 编辑，最多 32 条，清空即关闭。

内置关键词可跨 4096 字节续段识别。没有换行的尾部先提示疑似命中，内容变化可撤回。换行或断线收尾时再判定并创建快照。默认规则下，采集期间的重复 Watchdog 计入跳过次数，保留其他故障的采集机会。

默认捕获 **前 100 行 + 触发行 + 后 30 行**。前文不足时按实际行数保留。断线、复位、数据缺口、清空日志或修改规则会截断在采窗口并记录原因。最多同时采集 4 个，保留最近 16 个已结束的快照。退出前可导出包含原始 Hex 和链路信息的 JSON。

连接前可开启 **按时长捕获故障**，并将选择保存到连接方案。按主机读取时间保留触发前 2 秒（含起点）至触发后 1 秒（不含终点）的日志，触发行单独保留。同一批读取内仍按行序排列。前文最多 8,192 段、2 MiB，后文最多 4,096 段、1 MiB，按内部计费取先达到的上限。窗口显示实际行数及接收跨度。后窗无新行也可正常结束；截止时存在未结束的末行会标记截断。文件和示例缺少接收时钟，始终按行捕获。

大快照按页显示，右侧详情与展开视图可独立翻页。点击触发行号定位故障，使用复制按钮提取文本或“导出 JSON”保存完整快照。外部客户端可通过 `get_evidence` 读取触发行附近的日志、行号和链路信息，最多 128 KiB。

`workspace.json` 位于系统用户配置目录的 `wirepeek` 下。保存最多 24 个方案、显示偏好、触发规则和高亮。发送历史和日志不写入设置。

## 快捷键

| 快捷键 | 操作 |
| --- | --- |
| `Ctrl+Enter` / `Ctrl+Space` | 连接或断开 / 暂停或恢复显示 |
| `Ctrl+O` / `Ctrl+R` | 打开日志 / 开始或停止录制 |
| `Ctrl+F` / `F3` / `Shift+F3` | 搜索 / 下一条匹配 / 上一条匹配。选中后按 `Enter` 查看上下文 |
| `Ctrl+L` / `Esc` | 清空日志并保留快照 / 退出回看 |
| `Ctrl+B` / `Ctrl+J` | 显示或收起连接面板 / 快照面板 |
| `Ctrl+,` | 显示设置 |
| `←` / `→` / `Enter` | 分隔条获得焦点后调整宽度 / 还原默认。按住 `Shift` 加大步长 |
| `Enter` / `↑` / `↓` | 发送 / 上一条命令 / 下一条或草稿 |
| `F1` | 快捷键列表 |

macOS 可用 `⌘` 代替 `Ctrl`。系统占用组合键时可用工具栏按钮。

## 从源码启动

需要 Go 1.27.3+。`go.mod` 固定 MyGo v0.10.0，前端随程序嵌入。Windows amd64 源码首次执行 Go 命令前先在 PowerShell 运行 `.\scripts\prepare-openocd.ps1`。脚本按第三方清单双重核验下载包和可执行文件，离线可传入 `-Archive` 指定 xPack ZIP。`build.ps1` 和 `verify.ps1` 已包含这一步。Windows 需要 WebView2 Runtime，Linux 需要 GTK 3 和 WebKitGTK 4.1，macOS 使用系统 WKWebView。

```sh
go test ./...
go run .
```

Windows PowerShell 在仓库根目录执行。脚本先运行本机测试，再构建目标程序。Windows 构建还会输出含示例和文档的 ZIP 及其 `.sha256` 校验文件。

```powershell
.\scripts\build.ps1
.\bin\wirepeek-windows-amd64.exe
.\scripts\build.ps1 -TargetOS linux -TargetArch amd64 -OutputDir bin
.\scripts\build.ps1 -TargetOS darwin -TargetArch arm64 -OutputDir bin
```

`-TargetOS` 默认 `windows`，`-TargetArch` 默认 `amd64`，`-OutputDir` 默认 `bin`，相对路径以仓库根目录为准。首次构建需要下载 Go 依赖。Linux 和 macOS 可直接运行 `go build -trimpath -tags mygo_noinspector,mygo_nodownload -o wirepeek .`。

[开发路线](https://github.com/Liccsu/wirepeek/blob/dev/docs/roadmap.md) · [持续集成与发布](https://github.com/Liccsu/wirepeek/blob/dev/docs/ci.md) · [验证记录](docs/verification.md) · [MIT](LICENSE) · [第三方组件、来源及许可](THIRD_PARTY_NOTICES.txt)
