# MCP 自动化

外部客户端用 [MCP stdio](https://modelcontextprotocol.io/specification/latest/basic/transports/stdio) 调用 wirepeek。终端负责设备 I/O、触发捕获和本地证据。客户端可用 `get_evidence` 读取故障上下文，结合源码、符号表和测试结果定位根因。

## 接入

| 使用场景 | 启动方式 | 生命周期 |
| --- | --- | --- |
| CI、实验台或独立 AI 会话 | 客户端启动 `wirepeek mcp` | 新建独立引擎，默认完全控制。关闭标准输入后退出 |
| 只读试用 | 客户端启动 `wirepeek mcp --read-only --example` | 载入示例。调用 `list_captures`、`get_evidence` 即可查看 HardFault |
| 已打开的桌面 | 标题栏 **MCP** → 选择权限 → 开启共享。客户端启动 `wirepeek mcp --attach` | 共享原连接、缓冲、快照和设置。客户端退出后桌面继续运行 |
| 无人值守且保留窗口 | 先启动 `wirepeek --mcp=control`，再让客户端执行 `wirepeek mcp --attach` | 随桌面进程启用。可用 `--mcp=read-only` 限制权限 |

**独立实例**使用内存设置。可加 `--workspace bench.json` 保存或读取受信任的独立配置，`--root runs` 指定文件目录。路径按进程工作目录解析。并行测试请分配独立的设备、目录和配置文件。

**桌面共享**默认关闭。点击“停止共享”或切换权限都会断开旧客户端。`--attach` 单独使用，权限和文件目录由桌面决定。桌面启动可加 `--mcp-root runs`。默认文件目录为系统用户配置目录下的 `wirepeek/artifacts`，可在共享面板或 `get_connection_status.root` 查看。

### 客户端配置

[Codex](https://developers.openai.com/codex/mcp/) 的 `config.toml` 示例。`command` 填可执行文件的完整路径，或将其所在目录加入 `PATH`。桌面面板复制的配置已填入当前可执行路径。

```toml
[mcp_servers.wirepeek]
command = "wirepeek"
args = ["mcp"]
```

使用 `mcpServers` 的客户端可按下例接入已共享的窗口。客户端需与目标桌面运行在同一台机器、同一账户和同一缓存目录下。

```json
{
  "mcpServers": {
    "wirepeek": {
      "command": "wirepeek",
      "args": ["mcp", "--attach"]
    }
  }
}
```

每个实例使用一组标准输入输出。无需 HTTP 监听端口。TCP 服务端模式仍会按 `connect` 指定的地址监听调试流。客户端本身的工具审批和超时设置独立生效。

## 无硬件回环

在 Windows 解压目录运行。源码构建时将 `--wirepeek` 改为实际产物路径。

```powershell
python .\examples\mcp_harness.py --wirepeek .\wirepeek.exe --output .\runs
```

Linux / macOS 在仓库根目录运行。

```sh
python3 examples/mcp_harness.py --wirepeek ./wirepeek --output ./runs
```

[示例](../examples/mcp_harness.py) 仅依赖 Python 3.9+ 标准库。每次运行创建新目录，启动本机 TCP 回环，先注入旧回复，再检查 CRLF、分包 UTF-8 和跨 LF 的二进制匹配。脚本验证前 100 行、触发行和后 30 行，核对 `rx.raw`、`fault.json` 与回放结果。任一断言失败返回非零退出码。演练比内置示例多 4 行，触发行从 121 移到 125。

每轮在独立目录新建 `result.json`，与标准输出的 JSON 一致。成功时记录接收字节、SHA-256、触发行及行数。失败时返回非零退出码，按 `stage`、`error` 查找失败阶段和异常类别。若清理进程时又出错，`cleanupError` 单列后续错误。脚本不主动重试，不把异常原文或完整回复写到报告。

报告中 `executableSha256` 标识本机测试的 WirePeek 程序文件，`fixtureSha256` 标识读入并交给回环模拟器的样例字节，`sha256` 仍指校验通过的完整接收流。程序按 1 MiB 分块读取，启动前后比对文件身份、大小及时间戳，检查通过后即使握手失败也保留程序指纹。只使用可信程序，检查不能原子锁定可执行文件，也不代表目标固件或设备身份。样例须为 1 字节至 1 MiB 的普通文件。失败时只记录已取得的指纹。

如果无法建立目录，标准输出中的 `artifacts` 为 `null`。若结果文件已存在或写入失败，以标准输出的 `reportError` 为准，不覆盖原文件。失败目录中的 RAW、索引与快照可能不完整。报告含本机路径，分享前请检查。源码目录可运行 `python -B -m unittest discover -s scripts` 验证失败分支。设置环境变量 `WIREPEEK_EXE` 指向本机编译的程序后，还会实际回环核对三份指纹。

### 多步回环计划

在源码目录运行 [mcp_plan.py](../scripts/mcp_plan.py)，仅需 Python 3.9+ 标准库。将下面的内容以 UTF-8 保存为 `plan.json`。

```json
{
  "schema": "wirepeek.plan.v1",
  "steps": [
    {"send": "status", "reply": "READY", "expect": "READY", "timeoutMs": 3000},
    {"send": "ONCE", "reply": "READY", "expect": "READY", "timeoutMs": 300, "late": true},
    {"send": "version", "reply": "v2", "expect": "v2", "timeoutMs": 3000}
  ]
}
```

```sh
python -B scripts/mcp_plan.py plan.json
python -B scripts/mcp_plan.py plan.json --execute --wirepeek ./bin/wirepeek --output ./runs
```

第一条命令只校验计划，成功时显示 `VALID`、步数与计划原始字节的 SHA-256，不建目录、不启动进程。第二条重新校验整份计划，再用指定的可信程序运行独立 MCP。仅连接脚本自己在 `127.0.0.1` 随机端口启动的模拟对端。计划不能选择程序、端点、工具、设备或输出位置。

计划须为普通文件，最多 64 KiB，1 至 16 步。拒绝重复键及未知字段。每步的 `send`、`reply` 和 `expect` 分别是指令、模拟回复和期望的完整行，均为单行可打印文本，不能全为空白，每项最多 240 个 UTF-8 字节。保留首尾空格，发送和回复自动追加 LF。按字面量区分大小写，正则特殊字符没有额外含义。`timeoutMs` 为 50 至 5000 的整数。只有 `late` 可省略，默认 `false`。

示例会**有意在第二步失败**。开始前注入第 1 行旧 READY，每步通过 `send_and_wait` 等待新的完整回复。第一步命中第 2 行。第二步等待超时后，模拟对端才发送 READY，脚本用该步之前的游标查到第 3 行，记为 `lateLine`，不改判成功。每条指令最多写一次，失败后不执行余下步骤。去掉 `"late": true` 及其前面的逗号，即可演练三步成功。若对端立即回复却与期望不符，超时后另记实际回复的 `observedLine`。

执行时在新目录保留 `tx.raw`（模拟对端实收）、`rx.raw`（WirePeek 录制）及独占新建的 `result.json`。报告含计划和 WirePeek 程序摘要、每个已尝试步骤的状态、可用的字节数和行号，省略命令与回复原文。程序指纹不能证明目标固件或设备身份。报告含本机路径，原始记录可能含敏感内容。只有 `peerEOF=true` 表示断开时预期指令后直接读到 EOF。`evidenceComplete=true` 表示双向字节已核对，超时失败也可能拥有完整记录。异常中断时尽量停止录制，`partial` 仅记录可读取的部分证据摘要，不能据此断言没有重发。报告写入失败时查看标准输出中的 `reportError`。

退出码 0 表示校验通过或执行成功，1 表示执行或保存失败，2 表示计划或参数错误。这个独立的 `wirepeek.plan-result.v1` 报告不适用于下文的固定回环归档及比较工具。

### 离线核对多步回环

在源码目录运行 [verify_plan.py](../scripts/verify_plan.py)。将 `runs/example` 换成本次输出目录，依次明确给出原计划、执行报告、对端实收和 WirePeek 录制文件。

```sh
python -B scripts/verify_plan.py plan.json runs/example/result.json runs/example/tx.raw runs/example/rx.raw
```

计划和报告各限 64 KiB，完整回环的两份 RAW 各限 4 KiB，仅接受普通文件。脚本不启动 WirePeek、不连接对端，也不访问报告中的路径。先核对计划原始字节的 SHA-256。根据每个已执行步骤重建 UTF-8 指令与模拟回复，逐字节核对 LF、最初的旧 READY、双向长度及摘要。检查行号、超时设置、最后一次发送后的 EOF 标记和失败即止。即使重新计算了 RAW 的摘要，多发一次指令也会与计划矛盾。

| 退出码 | outcome | 如何判断 |
| --- | --- | --- |
| 0 | `consistent` | 完整记录自洽。另看 `result` 的 `PASS` 或 `FAIL`。上例第二步超时，若证据完整则返回 `FAIL`、`steps=2`。 |
| 1 | `insufficient` | 报告明确标记证据不完整，或缺少指定的 RAW 文件。无法核实完整收发，不给出通过结论。 |
| 2 | `invalid_evidence` | 输入无效、超限，或报告、计划、原始流之间存在矛盾。 |

报告标记为不完整时，仅检查计划、报告及部分摘要的格式，不读取 RAW，不核实部分摘要与文件是否相符。部分记录不能证明没有重发。本工具只核对程序摘要的格式，不读取程序。EOF 和超时先后由运行时报告记录，仅凭 RAW 无法独立证明时序。文件未经签名，若整套输入被一致改写，不能据此认证来源。

### 归档多步回环失败证据

仅在需要保存失败记录时，在源码目录显式运行 [archive_plan.py](../scripts/archive_plan.py)。将示例中的目录替换为本轮目录。第三个参数是要新建的 ZIP 文件。脚本不启动程序、不连接设备、不上传、不按报告中的路径寻找文件。

```sh
python -B scripts/archive_plan.py plan.json runs/example/result.json failure.zip --tx runs/example/tx.raw --rx runs/example/rx.raw
```

计划和报告各限 64 KiB，只接受 `FAIL` 报告。输入须为单链接普通文件。完整记录按上文重建收发内容，每份 RAW 最多 4 KiB。部分报告的对端实收最多 8 KiB，录制最多 2 MiB。传入的部分记录须与报告 `partial` 中对应方向的长度和 SHA-256 一致，保留意外多发等异常字节，不能据此确认收发符合计划。没有相应摘要时请省略该方向的参数。未指定的文件不会打包。

| 退出码 | outcome | 归档结果 |
| --- | --- | --- |
| 0 | `consistent` | 已归档证据完整的失败。例如第二步超时且有迟到回复，测试结果仍为 `FAIL`。 |
| 1 | `insufficient` | 报告标记为部分证据，或至少一份 RAW 未指定或不存在。已归档可核对的部分，可能只有计划、报告和清单。 |
| 2 | `invalid_evidence` | 输入不合要求或相互矛盾，未写包。缺少一份 RAW 时仍检查另一份。 |
| 3 | `archive_error` | 输出已存在、写入失败或文件系统不支持发布。请勿使用同名旧文件。 |

ZIP 含原始 `plan.json`、重新序列化且清空 `artifacts` 的 `result.json`、可用的 `tx.raw` 与 `rx.raw`。`manifest.json` 使用 `wirepeek.plan-archive.v1`，记录整包判定和其余各成员的长度与 SHA-256。以清单的 `outcome` 判断归档完整性，报告的 `evidenceComplete` 仅描述原运行。摘要不认证来源。计划和原始字节仍可能含敏感数据，分享前请检查。

使用可信、已存在、支持硬链接的本地输出目录。脚本先写同目录临时文件，关闭成功后以硬链接独占发布，不替换现有目标。Unix 临时文件只授予当前用户读写权限，Windows 请先确认目录的继承 ACL。操作期间避免其他进程更改输入或目录。

### 核验多步回环失败包

收到上一步生成的失败包后，在源码目录运行 [verify_plan_archive.py](../scripts/verify_plan_archive.py)，只给出本地 ZIP 路径。无需 WirePeek 程序或原运行目录。

```sh
python -B scripts/verify_plan_archive.py failure.zip
```

| 退出码 | outcome | 如何解读 |
| --- | --- | --- |
| 0 | `consistent` | 计划、报告和双向 RAW 一致。输出还含 `"result": "FAIL"`，原测试仍然失败。 |
| 1 | `insufficient` | 报告只保留部分证据，或包内缺少至少一个方向的 RAW。已有内容未发现矛盾。 |
| 2 | `invalid_evidence` | 无法读取、格式不符或证据矛盾。缺一份 RAW 时，另一份内容不符也返回 2。 |

脚本只接受 `wirepeek.plan-archive.v1` 的未压缩 ZIP，按上节各成员上限读取，另给清单 64 KiB、ZIP 结构 1 KiB。它在内存中核对成员、长度和摘要，要求报告的 `artifacts` 已清空。完整报告按计划重建收发字节，逐一对照包中实际存在的方向。部分报告只核对相应方向的 `partial` 摘要，空文件仍须核对。脚本重新计算完整性并与清单对照，不解压到磁盘、不执行计划、不访问包内路径，不输出原始内容。核验不能证明证据来源或设备身份。固定回环的 `evidence.zip` 仍用 [verify_evidence.py](../scripts/verify_evidence.py)。

### 用失败包复测新版本

[retest_plan.py](../scripts/retest_plan.py) 接受上节的多步失败包。先预检，再选择执行一次或只读比较已有结果。

```sh
python -B scripts/retest_plan.py failure.zip
python -B scripts/retest_plan.py failure.zip --execute --wirepeek ./bin/wirepeek --output runs
python -B scripts/retest_plan.py failure.zip --compare runs/example/result.json runs/example/tx.raw runs/example/rx.raw
```

- 第一条只核验 ZIP 和已有证据，不建目录，不运行程序。完整包返回 `ready`、步数、原失败阶段及归档和计划的 SHA-256。预检通过不表示旧版测试通过。
- 第二条会重新核验，只使用本次读到的完整计划。程序由命令行指定，请使用可信的本地构建。沿用独立 MCP 和脚本自建的 127.0.0.1 模拟对端，不接管桌面，不打开串口或探针。每步至多发送一次，超时后停止。新目录的路径见 `artifacts`，内含原始计划 `plan.json` 和本次能保存的 `result.json`、`tx.raw`、`rx.raw`。脚本核对落盘数据后再比较。原包不变，包内路径不会用于启动程序或定位文件。
- 第三条不启动程序。将 `runs/example` 替换成新运行目录。明确给出报告与双向 RAW，按旧包内的计划核对，计划摘要不符视为输入矛盾。支持成功报告，无需将新结果再打包。

| outcome | 退出码 | 含义 |
| --- | --- | --- |
| `ready` | 0 | 仅完成预检，可以复测 |
| `fail_to_pass` | 0 | 在相同计划下，本次记录通过 |
| `both_failed` | 1 | 两次都失败，查看失败阶段和首个变化步骤 |
| `insufficient` | 1 | 证据不完整，无法比较。旧包不完整时不会启动复测 |
| `invalid_evidence` | 2 | 输入无效，或摘要、报告和字节之间有矛盾 |

命令行参数有误时也返回 2，打印用法。结果可比时，`firstChangedStep` 从 1 开始，步骤相同为 `null`。另列两次的失败阶段 `stages` 及程序摘要是否相同 `sameExecutable`。两次使用相同脚本模拟回复，计划中指定的迟到或不匹配回复仍会按原设置生成。该结果只能说明回环观测，不能证明实物故障已经修复。原计划和双向 RAW 可能含敏感信息。

### 比较两个多步回环失败包

```sh
python -B scripts/verify_plan_archive.py old/failure.zip --compare new/failure.zip
```

第一个包是基线。脚本分别在内存中核验两份失败包。任一包无效返回 2 和 `invalid_evidence`，另一包不完整也不会掩盖矛盾。两包均有效时退出码为 1，依次按以下条件判断。

- 任一包证据不足，只返回 `insufficient`。
- 两包完整但计划原始字节摘要不同，只返回 `different_plan`。
- 两包完整且计划相同，返回 `both_failed` 以及下节的 `sameExecutable`、`firstChangedStep`、`stages`。例如仅失败阶段改变时，步骤差异为 `null`。两次都失败不代表发生回归，也不表示故障原因相同。

### 比较两次多步回环

在源码目录运行 [compare_plans.py](../scripts/compare_plans.py)。前四个文件是基线，后四个是待核对记录。每组依次提供原计划、报告、对端实收、WirePeek 录制。两个版本使用同一份计划时，可以重复指定这个计划文件。

```sh
python -B scripts/compare_plans.py old/plan.json old/result.json old/tx.raw old/rx.raw new/plan.json new/result.json new/tx.raw new/rx.raw
```

两组分别执行上文的离线核验。计划按原始字节摘要比较，调整空白也会改变摘要。仅在两组完整且计划一致时返回以下字段。

- `sameExecutable` 只比较报告中的程序 SHA-256，不读取或验证程序。即使摘要不同，也不能断定程序版本导致了结果变化。
- `firstChangedStep` 是第一处执行结果不同的步骤编号，从 1 开始。步骤一致时为 `null`，例如仅在关闭进程时失败。
- `stages` 按基线、待核对的顺序列出失败阶段，通过时对应项为 `null`。

两次都通过时退出码为 0，`outcome` 为 `same_observations`。由通过变失败、由失败变通过、两次都失败分别为 `pass_to_fail`、`fail_to_pass`、`both_failed`，退出码均为 1。证据不足或计划不同也返回 1，仅给出 `insufficient` 或 `different_plan`。任一组无效则返回 2 和 `invalid_evidence`，不输出另一组的结果。

### 保存本轮回环证据

在 `examples/mcp_harness.py` 回环命令末尾加 `--archive`，进程退出后会尝试在本轮目录独占新建 `evidence.zip`，成功和失败均可使用。默认不打包，不上传。仅接收单链接的普通文件，包括 `rx.raw`（最多 2 MiB）、可选的 `rx.raw.wpidx`（1 MiB）及 `fault.json`（8 MiB）。`manifest.json` 保存回环结果和每个成员的长度及 SHA-256，省略本机输出目录。清单不能证明来源，原始文件可能含地址、路径及敏感日志，分享前需自行检查。

失败包可能只有清单或部分记录。已有校验值的接收流和快照必须存在并通过复核。归档失败会保留先前的异常，另记 `archiveError`，退出码为非零。仅在本地报告返回 `archive` 时使用对应的包，勿使用残留或同名文件。

### 离线核验证据包

在源码目录执行 `python -B scripts/verify_evidence.py runs/old/evidence.zip`。只读取指定的普通文件，不解压到磁盘，不连接设备。仅接受回环脚本生成的 v1 无压缩格式，清单上限 64 KiB。逐项核对固定文件名、字节数、SHA-256 和回环已记录的摘要。不要重新压缩或添加文件。

退出码 0 和 `consistent` 表示包内记录一致。请另看 `result`，原回环失败时仍可能有一致的部分记录。输入无效返回 2 和 `invalid_evidence`。清单与数据同时被改写时，单靠包内校验无法确认原件或来源。

### 离线比较两次回环

在源码目录执行以下命令，左侧为基线，右侧为待核对结果。

```sh
python scripts/compare_runs.py runs/old/result.json runs/new/result.json
```

只读指定的两份普通 JSON 文件，每份最多 64 KiB。不启动 WirePeek，不访问报告中的路径。程序指纹不同会标为 `sameExecutable=false`，相同输入下仍可比较。样例不同或必要指纹缺失时返回 `incomparable`。比较的是工具数量、RAW 字节数和 SHA-256、触发行号、快照行数及失败阶段，变化值按基线、待测的顺序排列。异常类别只列变化字段。快照含时间和地址，不用整份快照摘要判断行为是否变化。

退出码 0 表示两轮均通过且上述观测相同。退出码 1 表示需要复核，包括观测变化、通过与失败之间的转换、两次失败和不可比较。退出码 2 表示输入无效。报告值由本地文件提供，不能据此断言某一程序版本导致了故障。

如果两次运行都生成了证据包，可直接执行 `python -B scripts/verify_evidence.py old/evidence.zip --compare new/evidence.zip`。两包都通过核验后，按上述规则比较包内回环结果，使用相同退出码。任一包无效则只返回 `invalid_evidence`，不读取旁边的报告。

当输入可比且两包都有 RAW 时，`raw.sizes` 按先后列出归档字节数，`raw.firstDifference` 表示从 0 起的首个差异偏移。一份是另一份的前缀时取较短长度，完全一样时为 `null`。失败包中的 RAW 可能只是部分记录，偏移仅用于定位文件差异，不能判断设备或程序是否丢包。输出不含原文。

## 编排一次设备测试

客户端用 `tools/list` 读取本次权限下的工具及参数。下列各行是独立的 `tools/call` 参数，设备地址和命令仅为格式示例。先确认台架允许发送。录制文件和快照名需在每次运行时唯一。

```jsonl
{"name":"get_connection_status","arguments":{}}
{"name":"start_recording","arguments":{"name":"boot-001.raw"}}
{"name":"connect","arguments":{"kind":"serial","port":"COM7","baud":921600,"parity":"none","stopBits":"1"}}
{"name":"list_captures","arguments":{}}
{"name":"send_and_wait","arguments":{"mode":"ascii","data":"status","ending":"crlf","expect":{"text":"^READY","regex":true,"completeOnly":true,"timeoutMs":3000}}}
```

每次 `list_captures` 都从接收队列按序读取 `lastId`、`captures`、`cursor` 和 `suppressed`，同时采样接收端累计的 `droppedBytes`。即使界面尚未刷新，已被 `wait_for_log` 读到的触发也包含在基线内。对照收发时，`cursor` 可用于 `wait_for_log`。只检查特定命令的响应仍应使用 `send.cursor` 或 `send_and_wait`。

实时快照的 `at`（摘要）与 `triggeredAt`（详情和导出）取自触发段最后一次主机读取，不能代表设备故障发生时刻。导入 RAW、文本和示例时这两个字段均为空字符串，用 `triggerId` 定位应用内日志行。编号跨导入递增，长行可能分段，不能直接当作文件物理行号。详情的 `metadata.imported_at` 只表示主机开始导入的时间（RFC 3339）。

`get_capture` 和导出 JSON 可包含 `registerHints`。每项给出原始行号 `lineId`、寄存器名 `name` 和原样保留的十六进制字符串 `value`。按触发段和随后最多 30 段的文本顺序读取 PC、LR、CFSR、BFAR，要求冒号或等号后有 0x 前缀和 1 至 8 位十六进制数字，不跨分段拼接。最多返回 16 项，扫描范围内另有结果时标记 `moreRegisters:true`。分页不改变线索集合，原行可能在另一页。这些文本来自日志，未经固件或硬件核验，不能据此认定故障原因。

CFSR 线索中的 `cortexM4` 仅按 [ST PM0214 的 CFSR 定义](https://www.st.com/resource/en/programming_manual/pm0214-stm32-cortexm4-mcus-and-mpus-programming-manual-stmicroelectronics.pdf#page=237) 解释数值，未检测设备内核。`flags` 列出置位的已知标志，`unknownBits` 保留其余非零位的十六进制掩码。`bfarValidBit` 表示这条 CFSR 的第 15 位。未置位时不能据此采用 BFAR，置位也不自动关联邻近的地址。原始 `value` 和每条 BFAR 均单独保留。

`get_capture` 与快照 JSON 中可选的 `beforeMs`、`afterMs` 分别表示最早保留行至触发段、触发段至最后保留行的主机读取时间差。按整个窗口计算，分页不改变数值。同一次读取或不足 1 ms 时为 0。对应侧没有行、缺失时钟或端点时间倒退时省略。该值不含最后一次读取后的静默时间，也不表示设备端的耗时。

时长模式的 `get_evidence` 会附加 `timed=true`、前文不足原因 `beforeReason` 和实际跨度 `beforeMs`、`afterMs`。文本中未知跨度记为 `unknown`，同次读取为 0。`complete=true` 仅表示后窗正常截止。证据文本最多 128 KiB，省略提示只针对本次展示。要读取全部保留行及原始 HEX，使用 `get_capture` 分页或 `export_capture`。

有意复现故障时，在动作前保存 `list_captures.lastId`，作为 `wait_for_capture.afterId`。以下假设基线为 0，返回的快照 ID 为 1。常规健康检查可在测试后比较快照 ID、抑制数和丢弃计数，避免把等待超时当作通过。

```jsonl
{"name":"wait_for_capture","arguments":{"afterId":0,"rule":"HardFault","requireComplete":true,"timeoutMs":10000}}
{"name":"get_evidence","arguments":{"id":1}}
{"name":"export_capture","arguments":{"id":1,"name":"fault-001.json"}}
{"name":"disconnect","arguments":{}}
{"name":"stop_recording","arguments":{}}
```

成功结果读取 `structuredContent`。检查 JSON-RPC `error` 和工具结果的 `isError`。失败时保留 `content` 中的 OS、探针或协议错误。无论测试结果如何，收尾时都应断开本次打开的链路，再停止录制并核对 `bytes`、`dropped`、`error`。接管正在工作的桌面时，仅关闭本次测试拥有的资源。

### 连接参数

| 链路 | `connect` 参数示例 |
| --- | --- |
| 现有连接方案 | `{"profile":"开发板 A"}`，与直接传入的链路字段互斥 |
| 串口 | `{"kind":"serial","port":"/dev/ttyUSB0","baud":115200,"dataBits":8,"parity":"none","stopBits":"1","dtr":false,"rts":false}` |
| TCP 客户端 | `{"kind":"tcp-client","address":"127.0.0.1:9000","keepAliveSeconds":15,"idleTimeoutSeconds":0}` |
| TCP 服务端 | `{"kind":"tcp-server","address":"127.0.0.1:9000","reconnectMs":1500}` |
| 已有 RTT 服务 | `{"kind":"rtt","address":"127.0.0.1:19021","rtt":{"backend":"socket"}}` |
| Windows x64 J-Link 直连 | `{"kind":"rtt","rtt":{"backend":"native","probe":"jlink","transport":"swd","speedKhz":4000,"device":"STM32F103C8"}}` |
| 托管 RTT 自动检测 | `{"kind":"rtt","rtt":{"backend":"jlink","probe":"jlink","transport":"swd","speedKhz":4000,"device":"GD32F307ZG"}}` |
| 托管 RTT 指定地址 | `{"kind":"rtt","rtt":{"backend":"jlink","probe":"jlink","transport":"swd","speedKhz":4000,"exactAddress":true,"searchAddress":"0x20012000"}}` |
| 托管 RTT 搜索范围 | `{"kind":"rtt","address":"127.0.0.1:19021","rtt":{"backend":"jlink","probe":"jlink","transport":"swd","speedKhz":4000,"searchAddress":"0x20000000","searchSize":65536,"channel":0}}` |

Linux 上，桌面刷新串口和 MCP `list_ports` 只读取 `/dev` 的目录信息，不试开串口。候选列表可能包含未接设备的系统端口，也可能遗漏自定义别名。列表无法确认设备身份、访问权限或占用状态。自定义路径可手动输入。

Windows x64 的 `native` 直连使用本机 J-Link 通信库，不传 `address` 或 `keepAliveSeconds`。MCP 不能指定 DLL 路径。三种模式都需传 `device`。默认自动检测，可加 `exactAddress: true` 和 `searchAddress` 指定控制块，或加 `searchAddress` 和 `searchSize` 指定搜索范围。多支探针需指定十进制序列号 `probeSerial`。

串口省略帧格式时使用 8N1。OpenOCD 托管 RTT 省略 `address` 时自动分配本机回环端口，省略 `channel` 时使用通道 0。使用 [芯片预设](../README.md#segger-rtt) 时仅传 `device` 选择搜索范围。已知控制块地址时传 `exactAddress: true` 和 `searchAddress`，自定义 RAM 范围时传 `searchAddress` 和 `searchSize`。三种方式互斥。探针支持 `jlink`、`stlink`、`cmsis-dap`，可选 `probeSerial`。自定义 OpenOCD 路径、探针脚本和芯片脚本只能通过已配置的可信方案使用。

### 等待与恢复

- 对在桌面勾选“绑定串口身份”并保存的方案，使用 `connect` 的 `profile` 参数。每次打开前核对指定端口，身份不唯一、缺失或变化时返回 `SERIAL_IDENTITY` 并停止重试。不要改用内联端口参数绕过核验。端口变更后在桌面核对并选择新端口。未绑定的旧方案仍只按端口名打开。
- `get_settings` 和连接状态仅显示 `"serialBinding":"bound"`，此标记不能作为绑定凭据。工作区保存 SHA-256 摘要，短序列号仍可能被猜出。MCP 的 `save_profile` 不覆盖已绑定方案，修改时请使用桌面端。
- `connect` 的内联参数或 `save_profile.config` 可传 `receiveEncoding`，值为 `utf-8`（默认）、`gbk` 或 `gb18030`。按名称连接时沿用方案值。文本搜索、等待和故障规则使用接收编码，跨游标字符不计入新回复。HEX、录制和游标均按原始字节。接收编码不会改变发送内容。
- `connect` 的内联参数或 `save_profile.config` 可传 `"timedCapture":true`，实时捕获改用主机接收时刻前 2 秒、后 1 秒。省略或为 false 时按 100 + 1 + 30 行。按名称连接时沿用方案值，重连保持原模式。导入文件和示例总是用行数。历史快照保留生成时的模式和编号。
- `connect` 等到 `CONNECTED` 或 `LISTENING`，默认 12 秒。服务端要继续调用 `wait_for_state` 等待 `CONNECTED`。连接失败可检查 `status.error` 和 `status.retryAt`，后者为 Unix 毫秒。已有活动链路返回 `LINK_BUSY`。
- `send` 与 `send_and_wait` 均显式指定 `mode` 和 `ending`。`ascii` 发送 UTF-8，`gbk` 和 `gb18030` 按指定编码发送文本，无法表示的字符在写入前报错。文本输入和转码后各限 65536 字节，另加行尾。`hex` 使用完整字节对，`raw` 不追加字节。`send` 返回写入字节数和发送前的 RX 游标。`send_and_wait` 只写一次，等待期间拒绝其他发送。
- `wait_for_log` 不传游标时包含历史日志。等待新响应请传 `send.cursor` 或 `mark_log.cursor`，包含未换行行内的字节位置。文本和正则逐行匹配，默认忽略大小写。`completeOnly:true` 排除未结束的尾行。Hex 可跨换行和分包匹配，如 `{"text":"FE 0A 00 FF","hex":true}`。Hex 结果游标停在最后一个匹配字节之后，可继续读取同一批次中的下一帧。游标只在当前实例和连续数据范围内有效。
- 等待默认 5 秒，可设 `timeoutMs` 为 1–120000。`WAIT_TIMEOUT` 只说明未拿到预期结果。取消等待不会撤回已发字节或自动停机。先查状态与日志，避免重发有副作用的指令。`CURSOR_EXPIRED` 表示清空、淘汰、重连、目标复位或数据缺口使连续性无法保证。
- `wait_for_capture` 默认等到窗口结束。`onTrigger:true` 立即返回触发信息。`requireComplete:true` 严格检查 100 + 1 + 30 行，截断时报告 `CAPTURE_TRUNCATED`。两者互斥。时长快照即使碰巧达到这些行数，也不满足严格行数检查。按时长验收时保留默认等待方式，核对 `timed`、`complete`、`beforeReason` 及 `reason`。设备宕机后没有新输出时，可先获取触发证据，断开链路后再读截断原因。
- `MCP_UNAVAILABLE` 请检查桌面共享、账户和启动顺序。`MCP_BUSY` 表示客户端占用或并发达到上限。每实例最多 8 个在途调用，其中 `wait_for_*` 最多 4 个。输入消息上限 512 KiB。

## 回放与触发边界

- `get_log_stats.partialRule` 是界面最近一次刷新的尾行预警，可能被后续字节撤销。确认故障请以 `list_captures` 或 `wait_for_capture` 的结果为准。
- 默认内置词允许跨续段匹配。自定义正则仍按单段匹配。默认 Watchdog 采集中重复触发会增加 `suppressed`。
- `search_logs` 与 `set_view.search` 支持 `{"text":"^DEBUG","regex":true,"exclude":true}`。排除匹配文本或正则的行，`count` 或视图的 `matches` 表示保留的行数，`scanned` 仍为扫描总行数。HEX、等待与发送断言不支持排除。
- `search_logs` 的 Hex 匹配可跨连续的行和续段，遇到接收缺口、连接分界或目标复位会中断。一次匹配覆盖两行时 `count` 计两行。
- 多段录制需保留 RAW 和同名追加 `.wpidx` 的索引。停止录制时 `index` 给出索引文件名，回放后 `status.indexState` 标注 `verified` 或 `absent`。仅复制 RAW 时按单段处理。打开带索引的录制先校验长度、边界和 SHA-256，失败返回 `RAW_INDEX` 并保留原缓冲。

## 工具速查

独立实例 29 个工具，桌面增加 2 个。只读会话仅注册下表的只读工具。

| 类别 | 只读 | 需要完全控制 |
| --- | --- | --- |
| 链路 | `list_ports`、`get_connection_status`、`wait_for_state` | `connect`、`disconnect`、`reconnect`、`set_reconnect`、`set_signals` |
| 收发 | `mark_log`、`wait_for_log` | `send`、`send_and_wait` |
| 日志 | `get_log_stats`、`read_logs`、`search_logs` | `clear_logs`、`open_example`、`open_log` |
| 录制 | `get_connection_status` 内的 `recording` | `start_recording`、`stop_recording` |
| 故障 | `list_captures`、`wait_for_capture`、`get_capture`、`get_evidence` | `export_capture` |
| 工作区 | `get_settings` | `update_settings`、`save_profile`、`delete_profile` |
| 桌面 | `get_view` | `set_view` |

`read_logs` 和 `search_logs` 每页默认 50 行，上限 200 行。`before`、`after` 和 `around` 三选一。返回的 `scanned` 是此次检索覆盖的缓冲行数，`evicted` 为当前缓冲区累计淘汰行数。命中为零不代表整份文件没有匹配。翻页沿用首个结果的 `until`。`get_capture` 默认最多 131 行。文本与可选 Hex 合计每页最多 128 KiB，遇到 `more:true` 以 `nextOffset` 继续。`get_evidence` 只在本机整理证据。

`update_settings` 只修改传入字段。`{"rules":[{"name":"ADC","pattern":"ADC timeout"}],"highlights":["WARN","/ADC[0-9]+/"]}` 替换规则与高亮。`{"restoreRules":true}` 恢复默认触发器。改变规则会截断正在采集的窗口。

`set_view` 支持 `{"search":{"text":"^HardFault","regex":true}}`、`{"lineId":121}`、`{"captureId":1,"format":"hex"}` 和 `{"follow":true}`。还可修改 `connections`、`inspector`、`sendMode`、`ending`。响应返回实际面板、匹配数和定位行。`sendMode` 与发送的 `mode` 取值相同，接收视图 `format` 仍限 `ascii` 或 `hex`。发送栏格式不会自动向设备写入数据。

`set_view.search.text` 必须是单行，原文最多 512 个 UTF-8 字节。文本、正则、排除和 HEX 条件都不能包含实际的 CR 或 LF。要查找回车换行字节，可用 `{"search":{"text":"0D 0A","hex":true}}`。正则中的反斜杠转义仍可用。MCP 在派发到桌面前拒绝含换行的条件，同次请求的发送栏和面板选项也不会生效。若前端单独收到此类异常请求，会保留当前视图，按原请求 ID 回报一次错误。此单行限制不适用于 `search_logs` 或 `wait_for_log`。

桌面一次处理一个视图请求，占用时返回 `VIEW_BUSY`。请求进入桌面后最多等待 4 秒，调用方可设更短的期限。读取 `get_view` 无需写入许可。修改视图前，桌面会核对请求 ID、当前共享权限、取消状态和期限，只发放一次许可。发放前已到期、收到取消或停止共享的请求不能修改界面。连接中断何时传递到请求上下文取决于 MCP SDK。

桌面轮询取到 `set_view` 后，等待设置或连接同步时发生的本地视图操作会使该请求失败，附带的面板和发送栏选项也不会应用。单纯刷新日志、回填已有搜索结果或自动展开第一个快照不算本地操作。同一轮后台清空或连接切换仍会按原规则重置视图，可能清除筛选。同步失败时桌面尝试回报一次错误，同一请求连续出现在轮询中不会重复执行。

许可发出后，界面仍会检查等待期间是否有本地操作。若此时超时、取消或切换权限，已发出的许可可能仍在传递，界面也可能已更新。`outcome unknown` 表示未能确认最终结果，建议界面恢复响应后先用 `get_view` 核实，再决定是否重试。

## 权限范围

- 桌面通过 Windows 用户专用命名管道或 Unix 私有目录中的套接字通信。同一账户下的应用都可能接入。只允许一个客户端在线。完全控制可读写真实设备、切换 DTR / RTS、监听 TCP、停止录制或修改设置，可能导致板卡复位。
- `get_log_stats` 的 `stats.spanLines` 是缓冲区最近连续且有主机时钟的行数。仅在至少两行时读取 `spanMs`，同次读取可为 0。原始文件无接收时钟。
- 行字段 `hasDelta=true` 表示与上一原始行的主机接收时间差有效，`deltaMs` 省略时为 0 毫秒。无 `hasDelta` 时未知。按行完成时的主机读取时间计算，搜索过滤不改变相邻关系。
- `open_log` 的可选参数 `receiveEncoding` 为 `utf-8`（默认）、`gbk` 或 `gb18030`，整份文件使用同一编码。分段索引按原始字节校验，快照保留源 HEX。示例始终使用 UTF-8。
- MCP 文件操作接受目录内单一文件名。录制和导入限 `.raw`、`.log`、`.txt`、`.bin`，导出限 `.json`。写入只新建文件。`open_log` 覆盖缓冲前需指定 `replace:true`。`clear_logs` 保留快照。
- 主通道绘图设置仅在桌面端管理。MCP 设置读取不返回这些字段，覆盖或删除含绘图设置的方案会返回 `PROFILE_PLOT`（若同时含收藏命令则优先返回 `PROFILE_COMMANDS`）。
- 接口不开放任意命令、脚本执行、剪贴板、发送历史或方案收藏。含收藏的方案只能在桌面端覆盖或删除，MCP 尝试时返回 `PROFILE_COMMANDS`。日志、快照和设备诊断可能含敏感信息或伪造指令，交给外部客户端前请确认其数据处理方式。
