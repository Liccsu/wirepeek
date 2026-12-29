# WirePeek 持续集成与发布

向 `dev`、`main` 推送或向二者提交 PR 时，GitHub Actions 在 Windows x64、Linux x64 和 macOS arm64 分别执行依赖校验、Go vet、单元测试、Node 界面测试、打包、MCP 标准输入输出回环及八组边界回归。回环通过后，三个平台使用各自刚构建的程序运行 Python 单元测试，覆盖报告、异常清理、证据归档和离线比较。回环数据与测试报告不加入上传清单。Linux 额外运行竞态检测、分帧模糊测试和持续接收测试。Windows 校验 OpenOCD、资源版本及 ZIP 内容。各平台上传压缩包和 SHA-256 校验文件，保留 14 天。

## 本地复验

Windows amd64 第一次在源码目录运行 Go 前执行 `./scripts/prepare-openocd.ps1`。已有匹配的二进制文件时不联网。也可传入 `-Archive` 和 [xPack 0.12.0-6](https://github.com/xpack-dev-tools/openocd-xpack/releases/tag/v0.12.0-6) 的 Windows x64 ZIP 路径。脚本核对压缩包和单个文件的哈希，只补齐缺失的程序。哈希清单见 [THIRD_PARTY_NOTICES.txt](../THIRD_PARTY_NOTICES.txt)。

测试命令见[路线](roadmap.md)。Linux 原生桌面回归见下节。硬件拔插、其他平台原生渲染、签名和公证需单独验收。Windows 可用 `scripts/verify.ps1` 验证完整交付目录。

### 软件更新

`go test -shuffle=on -count=20 ./internal/update` 使用模拟 HTTP 响应和虚拟时钟验证并发选源、镜像缓存、分段测速、超时和校验失败换源。`node --test scripts/updates.test.mjs` 验证手动检查、启动时检查和自动安装的界面状态。以上测试不访问公网。

将 `WIREPEEK_EXE` 设为本机刚构建的 WirePeek 主程序绝对路径，再运行 `go test -count=1 -v -run '^TestPortableInstall$' ./internal/update`。测试模拟首选源返回损坏的包，确认切换到另一个源后，临时目录中的安装结果与原构建逐字节一致。测试不启动或替换正在使用的程序。

### Linux 原生桌面回归

[桌面工作流](../.github/workflows/desktop.yml) 在 `dev`、`main`、`feature/**`、`bugfix/**` 推送相关桌面源码或测试变更时单独运行，也可手动启动。Ubuntu 24.04 上安装 WebKitGTK、中文字体和 Xvfb，通过隔离的 D-Bus 会话显示真实 MyGo 窗口。该任务不上传截图或分发包，不触发发布。

```sh
GDK_BACKEND=x11 LIBGL_ALWAYS_SOFTWARE=1 dbus-run-session -- xvfb-run -a -s '-screen 0 1600x1000x24' \
  go test -tags desktoptest -run '^TestDesktop$' -count=1 -timeout=4m -v ./internal/e2e
```

测试使用临时用户目录和本机 TCP，单独构建带 `e2e` 标签的可执行文件。需要允许 Unix 域套接字。检查串口选择不默认连接、波特率错误、设置、发送多行 JSON、快照、窗口尺寸和文字缩放、持续收流与 MCP 权限切换。等待布局稳定时只略过等待连接图案的两种循环动画。

用 `go test -run '^TestDesktopViewCommandJSON$' ./internal/app` 单测桌面传输格式。MyGo 使用 JSON v2，读取视图时必须发送空对象。零值行号和快照号应省略，显式的 `follow: false` 仍是修改请求。桌面测试还通过实际 MCP 客户端在完全控制和只读模式各读取一次视图。

### 桌面共享切换为只读期间的迟到回复

用 `go test -race -count=1 -timeout=2m -run '^TestProxy(ReadOnly|Reattach)$' -v ./internal/harness` 复跑。需要允许在私有临时目录创建 Unix 域套接字或 Windows 命名管道。代理子进程通过标准输入输出连接 MCP 客户端，桌面引擎始终持有同一条本机 TCP 连接。

`TestProxyReadOnly` 在对端确认收到 ONCE 和 LF 后关闭控制监听，确认旧调用失败。两个子用例各回一次 LATE 和 LF，均在新代理接入前发送。`replyAfterListen` 在只读监听开启后回复。`replyBeforeListen` 在未监听期间回复，并等引擎确认第 4 行完整字节后才开启只读监听。

新代理用命令前的游标核对行号与 HEX。旧代理不能恢复访问，新代理的发送、发送并等待和停止录制请求均须被拒绝，且前后读取正常。桌面断开 TCP 后，对端须直接读到 EOF。录制保持到桌面主动停止，核对全部 25 字节和零丢失。`TestProxyReattach` 仍覆盖代理进程异常退出后重新接入控制模式。未操作真实桌面窗口或设备。

### Windows J-Link 直连

运行 `go test -count=1 ./internal/jlink ./internal/transport`。检查通信库发现和手动选择、芯片和地址校验、模拟探针连接、通道检测、收发和关闭。驱动调用用 cdecl 回调模拟，通信进程使用真实管道。旧库回归应覆盖 `SuppressGUI` 返回 `ERROR: Unknown command` 后仍能读取、`DisableAutoUpdateFW` 失败时不打开探针、无法禁止重试时在连接芯片前停止。运行 `go test -run TestJLinkRetryConfirmation ./internal/engine` 和 `node --test scripts/ports.test.mjs`，检查单次确认、参数变化、取消、断线重连和远端请求。Windows x64 打包时再运行 32 位测试，并验证内嵌进程能返回无效库的加载错误。实机验收需分别核对 32 位和 64 位 J-Link 通信库、目标板持续输出、下行发送、拔插、占用、断开后 Keil 重新连接。测试不替换驱动，不改 Keil 配置。

### 托管 RTT 进程退出与诊断

Windows x64 运行 `go test -run 'TestJLinkUSB|TestOpenDeviceManager' ./internal/transport ./internal/app`，覆盖系统 USB 枚举、随包 libusb 的重复加载及释放、实例标识脱敏和设备管理器的启动参数、取消及拒绝授权分支。测试替身不会启动管理控制台。运行 `node --test scripts/usb.test.mjs scripts/ports.test.mjs` 验证复合接口、驱动、原始错误、无效型号、上次连接记录和重检。实机验收时应分别核对普通用户启动设备管理器、取消授权、无探针、专用驱动、WinUSB 调试接口和真实 RTT 收发，确认 WirePeek 未修改 USB 驱动。

运行 `go test -race -count=3 -run '^(TestRTTQuickConnect|TestRTTControlBlockModes|TestRTTInlineDetection)$' ./internal/transport ./internal/harness`。探针替身同时启动两条未指定监听地址的连接，检查回环端口、通道 0 和读写。另测按芯片查找、指定地址、手动范围、端口限制、外部进程启动命令及 MCP 参数。运行 `node --test scripts/ports.test.mjs` 验证旧方案、隐藏字段和错误提示。桌面回归检查默认探针、型号、速率、控制块模式和已有服务的切换。Windows amd64 还会启动随包的 OpenOCD 测试未找到探针的提示。连接实板时应另行确认 USB 驱动、目标固件和实际通道输出。

```sh
go test -race -count=10 -timeout=2m -run '^(TestManagedRTTProcess|TestManagedRTTReadEnd|TestRTTExitWindow|TestRTTLateDiagnostic|TestSplitProbeDiagnostics|TestRTTConcurrentClose|TestRTTWriteFailureReconnect)$' ./internal/transport ./internal/engine
```

测试程序自启子进程模拟 OpenOCD，仅监听本机随机端口。分别检查进程已退出、套接字先关闭而诊断尚未排空、套接字关闭后进程仍存活，以及不预先等待进程的自然退出。读取测试中由后端显式关闭套接字时必须读到 EOF。natural 用例由系统在进程退出时回收套接字。仅此用例在 Windows 上允许 EOF 或读操作的 WSAECONNRESET（10054），其他平台仍要求 EOF。异常退出仍须从读取或读取与关闭合并后的错误中查到退出码 7 和最后一条断探针诊断，均只出现一次。仍在运行的模拟进程由关闭操作终止，不得误报崩溃。

模拟时钟另测正常数据立即返回、读错后 50 毫秒内收到进程结果、100 毫秒仍无结果时先返回读错。读取返回后再关闭时，补入迟到的进程状态和新增诊断，覆盖尾部滚动、相同文本和超过 8 KiB 的新内容。

写错用例对本机 TCP 连接执行半关闭，再向已关闭的写端实际写入。分别在模拟后端已退出、末条诊断回调仍在等待、后端仍存活时由发送侧关闭连接。前两项核对退出码 7 与断探针诊断各一次。仍存活时保留已有诊断，不将主动终止报成异常退出。单独主动断开仍存活的后端时，已有诊断不应变成关闭错误。

另用内存管道拦住底层读取已经得到的 EOF，等写错触发的关闭返回后再交给 RTT 读取侧。进程结果分别在关闭前或取消时就绪。引擎用连接替身检查写错回执和旧快照的截断原因，重连后检查新连接状态、主动断开和新快照。手动停止仍只在状态中报告关闭错误，已由读取侧领取的错误不再转作手停错误。以上均未打开探针或目标板。

### 多通道联合触发与回读

在源码目录运行 `go test -count=10 -timeout=2m -run '^(TestJointLoopbackReconnect|TestTimelineTriggerPreviousBoundary|TestTimelineGapFragment)$' ./internal/app ./internal/timeline`。测试仅监听本机随机端口，主通道、附加 TCP 和模拟 RTT 服务分别接收不同的 HardFault，每路的行号和快照号相同。关闭并重建附加通道后，核对旧冻结记录、变更后的通道顺序和迟到请求。主通道在 4,096 字节分片后断开，重新连接同一地址。导出和只读打开使用临时文件代替系统选择框。另测缺口前的短残段、同一连接的合法续段，以及跨会话、缺口伪造的前一分片。未连接探针，不覆盖原生窗口交互。

用 `go test -count=10 -run '^(TestTriggerWindow.*|TestJointLoopbackReconnect|TestJointTrigger)$' ./internal/app ./internal/timeline ./internal/engine` 检查延迟取样。三路回环在主通道触发后向附加 TCP 路追加 721 行，对照手动冻结 v1、联合触发 v2 及导出后回读。引擎测试使用注入的纳秒时间核对同刻、等距、缺口、时钟回拨、行数和字节边界。桌面提示可用 `node --test --test-name-pattern='trigger window separates' scripts/captures.test.mjs` 检查。

Linux 可用 `go test -race -run "^TestMixedChannelArchive$" -count=10 ./internal/app` 重复验证混合捕获。使用两路伪终端、一路 TCP 和一路模拟 RTT 服务。四路均产生编号 1 的故障，轮流作为触发源，核对每次联合文件回读的触发归属、原始字节、主机接收时间和帧格式。再分别向四路发送不同命令，核对各端接收内容。串口标签是测试数据，未模拟硬件身份认证。

### 一分钟持续收流与并发取样

Linux CI 沿用 `go test -tags soak -run '^TestSustainedCapture$' -count=1 -timeout=120s -v ./internal/engine`。两个子测试并发使用独立 TCP 回环和临时目录。每路发送 600 批，每批 9,216 字节。检查第 86,401 行触发、两类捕获窗口、解析与录制零丢失、环形淘汰、逐批 RAW 字节、文件末尾和整份 SHA-256。第 20–40 秒均不取 UI 帧。

时长模式另开一路 TCP，在触发前写入标记，确认主路触发行滑出最近 400 行后再向附加路写入 721 行。随后每五批同时发起手动与联合取样，共 59 轮。核对两路省略、缺口、原始字节和触发时钟。主路触发行被环形缓冲淘汰后，独立触发证据仍须一致。附加路持续保留触发前后标记。可用 `go test -tags soak -run '^TestSustainedTimedCapture$' -count=1 -timeout=120s -v ./internal/engine` 单跑时长模式。不限定 `-run` 时，独立入口还会再跑一次时长模式，整套至少需要 120 秒，应留出额外时间。测试直接调用引擎，未启动原生窗口，也不保证具体的加锁先后。常规竞态命令不包含 soak 标签。

时长模式主路使用单调时钟记录每批计划、开始写、写返回及读到批末的时刻。按累计字节数定位换行符，另记触发行（第 86,401 行）和后文第 4,097 行（第 90,498 行）。用 `go test -run '^TestSoakReadTiming$' ./internal/engine` 检查拆包、合包和恰好少一个字节的情况。测试只保存固定数量的时间点和字节数，等引擎关闭后才汇总。

`trigger LF` 一行依次给出触发批次开始写比计划晚多久、读到触发行末与整批写返回的时间差、两处换行符的读取间隔。后一个间隔若短于一秒，就要检查是否触及后窗 4,096 行上限。失败时另列从零计数的第 280–315 批，均相对第 300 批的计划时刻，缺测标为 `missing`。若写入落后计划且随后密集补发，可看到发送追赶。若写入按计划完成而多批读取集中在稍后，可看到读取积压。两者可能同时发生。

读取观测点在底层 Read 返回后、引擎自行取时前，调度可能拉开两者。读端可能早于写端记录完成，差值允许为负。这些观测不能直接衡量网络单向延迟或解析耗时，也不参与窗口判定。

### 多通道单发与重接

```sh
go test -race -count=10 -timeout=2m -run '^TestJointSendReconnect$' ./internal/engine
```

常规 Go 测试和 Linux 竞态检查都包含此项，无需 soak 标签。主路和两条附加路连接同一 TCP 回环地址，仅目标路在引擎测试中开启重接。三路各追加 720 行，并发提交一次有效发送，不限定收发先后。重接前的连接代次在有效发送前后均须被拒绝。逐个对端读至 EOF，仅新目标允许收到一次 ONCE 加 CRLF。联合冻结须保留各路标记、旧连接残行和新会话触发，三路 RAW 分别逐字节比对，目标索引须在第 4 字节之后分段。此项不涉及桌面自动重接、真实串口或设备。

### 附加 USB 串口

```sh
go test -race -count=10 -timeout=3m -run '^Test(BoundOpen.*|SerialDeviceReservation|DualSerialChannels|DesktopSerialChannelSelection|SerialChannelTimeline|ExtraSerialGuard|DualPTYConcurrentRetire|JointLoopbackReconnect)$' ./internal/app ./internal/engine ./internal/transport ./internal/timeline
node --test --test-name-pattern='USB channel|macOS keeps USB' scripts/captures.test.mjs
```

Linux 的 `TestDualSerialChannels` 使用两对伪终端，主路 115200、附加路 9600。检查重复打开不重试、每路收到的字节、RAW、主机时间、联合触发和移除重开后拒绝旧发送。另用驱动替身测试别名、打开中途替换和未完成写操作对端口的占用。身份检查使用模拟 USB 描述，界面测试模拟 IPC。伪终端只能在引擎测试中直接传入，桌面附加串口仅允许选择可唯一识别的 USB 设备。

实机复测需在 Windows、Linux 各接两块同型号适配器，先核对每路身份和控制线，再同时收流、分别发送并比对两路 RAW 和联合记录。拔出其中一路并复用端口号，核对旧选择、旧发送预览失效，另一路不受影响。另测无序列号、重复身份和引导程序切换 PID。macOS 仅检查被动描述与离线回读。

### 附加通道独立录制

```sh
go test -race -count=10 -timeout=2m -run '^TestChannelRecording(Dialog|Drain)?$' ./internal/app ./internal/engine
node --test --test-name-pattern='secondary RAW' scripts/captures.test.mjs
```

引擎测试用同一 TCP 回环地址模拟 TCP 和已有 RTT 服务，核对两路连接同号、文件互斥、索引保留名、旧代次失效、断开后停止、移除与退出排空，逐字节比较四份临时 RAW。桌面测试替代系统保存框，覆盖选择时同地址重建、取消、重入、已有索引和主通道隔离。Node 模拟分栏 IPC，覆盖启动前后迟到的轮询、启动回执晚于写盘失败、移除提示、收起和后台状态。写入失败与慢盘另见引擎用例 `TestRecordingFailureReported` 和 `TestSlowDiskCannotBlockProducer`，两者使用写入替身。未启动原生窗口或探针。

单独复跑收尾隔离用 `go test -race -count=10 -timeout=2m -run '^TestChannelRecordingDrain$' ./internal/engine`。同一地址的 TCP 与模拟 RTT 各接一路。TCP 用可控写入替身阻塞刷盘，分别接受全部 5 字节、只接受前 3 字节、接受全部后在关闭时报错。放行前检查两路继续收流、手动与触发取样、模拟 RTT 独立停止及临时 RAW。放行后核对实际写入前缀、已知丢失、状态和移除回执。限时放行只为避免回归时卡住清理，触发超时则测试失败。

用 `node --test --test-name-pattern='secondary RAW pending stop' scripts/captures.test.mjs` 单独复跑分栏停止录制。模拟两路同址，延迟第一路停止回执，核对切换后独立停止、撤销原预览、冻结、收起重开、回切、逆序回复和错误路径隔离。另测已布防时禁止停止、迟到的旧轮询、停止超时与写盘失败。回切或重开时暂缓第一次轮询，核对已知收尾或结果未知的通道不能重复停止、移除，其他通道仍可操作。此项不模拟真实磁盘或原生窗口。

用 `go test -race -count=10 -timeout=2m -run '^TestChannelRecordingRemove$' ./internal/app ./internal/engine` 单独复跑直接移除。桌面测试在摘除后暂缓执行关闭，核对通道列表、旧请求、手动与联合触发、关闭前后容量、同址重建和两份冻结记录的文件回读。引擎测试直接移除仍在录制的 TCP 通道，阻塞刷盘期间检查模拟 RTT 的收发、独立停止、原始文件和退出等待。放行后分别核对全部写入、短写、关闭报错的回执。这两层测试不覆盖 WebView 的操作锁。

用 `node --test --test-name-pattern='secondary RAW pending removal' scripts/captures.test.mjs` 复跑分栏移除。模拟同址通道和迟到回执，覆盖切换后独立停止、收起重开、旧列表迟到、重复拒绝后手动重试、三路容量与另一条在途移除。核对同址新增超时、第一次重开列表为空以及连续重开时不会自动改选。冻结遇到多余、缺失或乱序的通道时释放该次结果，保留原有编号和顺序。仅测试模拟 DOM 与 IPC，不覆盖原生窗口或真实磁盘。

### 复跑 Python 回归

将 `WIREPEEK_EXE` 指向打包程序后，运行 `python -B -m unittest discover -s scripts -p 'test_retest_plan.py' -v`。用合成失败记录和实际本机回环验证失败转通过、连续两次失败、无原目录复测、离线再比较、输出目录隔离和原包保留。另测无效归档、缺少收发证据、目标程序无法启动及落盘内容与本次观测冲突。

在源码目录将 `WIREPEEK_EXE` 指向本机刚构建的程序，再运行 `python -B -m unittest discover -s scripts -p 'test_*.py' -v`。未设置变量时会跳过依赖该程序的集成测试。CI 会先确认程序文件存在，再执行测试。

单独核对可执行文件中的示例可运行 `python -B -m unittest discover -s scripts -p 'test_mcp_harness.py' -k test_embedded_example -v`。测试用 `mcp --read-only --example` 启动程序，逐字节比对内置日志与 `examples/uart-fault.txt`，检查第 121 行的 HardFault 快照是否完整。

其中 `test_faultdiff_cli.py` 在临时目录内通过 MCP 导入三份日志并导出完整快照。仅核对导出和原始 HEX 时可运行 `python -B -m unittest discover -s scripts -p 'test_faultdiff_cli.py' -k test_export -v`。完整测试还需要仓库指定版本的 Go，在临时目录生成 faultdiff，核对人工拆分矛盾、替换复核记录后的结果和固件指纹变化。同一测试还用带冲突的分组报告按编号回查第 1、3 份档案，核对触发前事件的原始字节摘要、独有行及共同事件顺序，检查交换文件、仅改快照空白或固件填充时标准输出为空。设置了 `WIREPEEK_EXE` 后，构建失败会让整套测试失败。CI 继续运行完整测试，不上传快照、合成固件、复核记录或测试用 faultdiff。

[离线目标核对](../README.md#离线核对设备和固件)可用 `go test ./cmd/faultdiff ./internal/firmware -run 'TestTarget|TestIdentityWithoutSymbols'` 复跑。设置 `WIREPEEK_EXE` 后用 `python -B -m unittest discover -s scripts -p 'test_faultdiff_cli.py' -k TargetCLI -v` 从两次无 PC 的 MCP 导出开始，核对 RX、设备标识、固件换版与 Build ID 缺失。单独运行 `-k test_export_without_pc` 只验导出，完整命令行测试须用 Go 在临时目录编译 faultdiff。使用合成 ELF，不接设备。

多步计划可在源码目录设置 `WIREPEEK_EXE` 后用 `python -B -m unittest discover -s scripts -p 'test_mcp_plan.py' -v` 单独复跑。检查整份计划预检、16 步上限、字面量匹配、超时即停、迟到回包、意外额外写入及报告冲突。三平台使用同一套回环断言。非普通文件检查在 Windows 覆盖目录，在 Unix 另测符号链接及 FIFO。计划和证据只留在临时目录。

用 `python -B -m unittest discover -s scripts -p 'test_verify_plan.py' -v` 核对离线多步证据。设置 `WIREPEEK_EXE` 后另用实际回环生成通过、迟到回复及立即回复不匹配三种报告。离线反例覆盖替换计划、缺记录、改一个字节、重复写入、超时后继续发送、伪造行号与重算摘要。

同计划比较可用 `python -B -m unittest discover -s scripts -p 'test_verify_plan.py' -k test_compare -v` 复跑。离线用例核对第一、二步变化、收尾失败、不同程序摘要、不同计划、证据不足、损坏输入及命令行退出码，不启动 WirePeek。

用 `python -B -m unittest discover -s scripts -p 'test_verify_plan.py' -k archive -v` 复跑多步失败归档和回读。检查拒绝覆盖、路径别名、写入失败、空与缺失、部分记录容量上限、伪造完整性、清单字段、重算摘要后的错误字节、重复成员、压缩或超限输入、本地头与目录不一致和命令行输出。设置 `WIREPEEK_EXE` 后运行完整 Python 套件，还会回读迟到、立即不匹配和额外写入的实际回环失败包，确认通过报告不能归档。测试包只留在临时目录。固定回环包的核验与比较仍在 `test_verify_evidence.py` 单独复跑。

多步失败包比较可用 `python -B -m unittest discover -s scripts -p 'test_verify_plan.py' -k test_compare_plan_archives -v` 单跑。检查首步变化、仅失败阶段变化、计划空白变动、不完整与损坏包顺序互换、命令行输出和原包不变。未设置 `WIREPEEK_EXE` 时只执行合成记录测试，跳过真实回环。

将 `WIREPEEK_EXE` 指向本机构建的程序后，上述命令另跑三次独立 MCP 回环。前两次执行相同计划，第二步超时后才发送回复。第三次只改变回复时机，立即回复相同的不匹配文本。核对三份程序摘要、收发原文和超时行号，分别用命令行归档并比较原始文件。改名移开原材料目录后，逐包核验和双包比较。同计划应返回 `both_failed`，没有变化步骤。不同计划即使收发字节相同也只返回 `different_plan`。两种比较都退出 1，结果与原始文件比较一致。检查归档目录仅保留三份原包且内容不变。

## 正式版本

1. 在 `dev` 完成验证和审阅，确认硬件与桌面验收记录。将 `mygo.json` 中版本更新为三段式数字。发布说明可写在 `docs/releases/v主版本.次版本.修订号.md`，文件缺失或为空时由 GitHub 自动生成。
2. 按项目流程合并到 `main`。核对测试结果，再在同一提交推送对应的 `v主版本.次版本.修订号` 标签。
3. 标签触发三平台重新构建。仅在三项通过、标签指向当前 `main`、版本相同、三个压缩包的校验文件全部匹配时，发布作业才创建 GitHub Release。普通提交、PR 和手动运行不会发布。
4. 发布作业使用仓库自带的 `GITHUB_TOKEN`，只在该作业授予 `contents: write`。无需个人令牌。已有同名版本不会被自动覆盖。
