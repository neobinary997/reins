# 用 Coding Agent 修复 CSV 解析

在仓库根目录执行以下命令。默认使用预设模型，依赖本机 Go 工具链。

```sh
go test -count=1 -v ./examples/coding
go run ./examples/coding -out "$(mktemp -d)"
```

原始 [ParseLine](testdata/project/parser.go) 用逗号直接分割字符串，遇到 `"Doe, Jane"` 就多拆一个字段。[公开测试](testdata/project/parser_test.go)覆盖引号内逗号和双引号转义。[独立测试](testdata/compat_test.go)检查函数签名、普通行、连续和首尾空字段，并确认空输入仍然返回非 nil 的空切片和 nil 错误。即使变成可变参数后仍可用一个字符串调用，签名变化也会使独立测试失败。

| 临时项目 | TestCSV | TestCompatibility |
| --- | --- | --- |
| 初始快照 | fail | pass |
| 保留空行处理 | pass | pass |
| 去掉空行处理 | pass | fail |

两个预设项目在独立目录内并行执行。每个项目内部的工具按原顺序执行。预设模型按实际工具结果决定下一步，先搜索和读取，再写入预设修复、运行公开测试并答复。它显式模拟第一次请求超时后重试。两次 Run 都应正常结束，各有 4 个 Step、5 个 Attempt 和 4 个工具调用。命令确认回归组出现预期失败后正常退出。

stderr 实时显示带项目名的模型、工具和验收进度，不含消息、工具参数或测试输出。stdout 按 `compatible`、`regression` 顺序汇总。每组的 `duration` 仅计 Run，`acceptance` 计独立测试与评测，`elapsed` 从创建项目计到取得结果。`total` 为整个批次的墙钟时间，包含归档与清理。两个项目的耗时有重叠。出现失败时，`first_failure` 给出按报告顺序首个失败的检查，`expected regression detected` 表示对照生效。

应用在 Run 结束后才安装独立测试，以 `go test -json` 重新执行两项测试。命令按 `TestCSV` 和 `TestCompatibility` 两个检查名核对预期结果，调整报告顺序不会改变验收结论。缺失报告会让依赖它的检查返回证据不足，损坏的报告或没有执行到指定测试会产生检查错误。[端到端测试](acceptance_test.go)还会移除临时项目、读回 JSON 并重复离线评测。预设实验验证执行和判定流程，不能证明真实模型的修复能力。

## 批量评测与跨轮隔离

用同一套用例评测两版预设修复。分别验证单轮和三轮执行，再故意复用同一目录，验证环境检查能发现上一轮的残留。

```sh
go test -count=1 -run '^TestBatch(CodingAgent|SharedProjectDetectsResidue)$' -v ./examples/coding
```

[`TestBatchCodingAgent`](batch_test.go) 在每版上调用一次 [`batch.Run`](../../docs/batch.md)，每轮依次执行 CSV 修复和只读查询。`Repeats: 3` 时，每版共 6 个样本。每次修复都从初始项目复制源码，重新创建预设模型，检查目录中没有上一轮的标记文件和隐藏测试。[`runCSV` 和 `collectCSV`](acceptance.go) 分别执行 Agent 和独立测试。采集阶段写入标记，清理完成后父目录应为空。只读查询复用不可变数据和 Agent，直接检查对查询工具结果的回答。

项目清理后，测试将两版结果分别通过 [`result.Archive()`](../../docs/batch.md#多轮归档) 写入 JSON，再解码并调用 `Restore()`，按轮核对实验和 Run ID。连续两次调用 [`batch.Compare`](../../docs/batch.md#跨轮统计比较)，两份比较结果应完全一致。每轮都应找到一例 `TestCompatibility` 回归和一例两版均通过的查询。三轮汇总有 6 个配对，基线通过 6 个，候选通过 3 个。比较期间模型、查询工具和独立验收的调用次数保持不变。

对照测试 `TestBatchSharedProjectDetectsResidue` 让三轮修复共用目录。第一轮写入标记并安装隐藏测试，后两轮都应在应用的 `Prepare` 阶段发现残留并跳过 Run。移除标记后，单独留下的隐藏测试也应被识别。SDK 负责调度和调用清理函数，应用负责重置目录和检查初始状态。

现有命令行示例仍按原方式并行运行两个项目、保存索引和归档。

### 新旧版本追问基线

[单题对照](revision_baseline_test.go)复用下面的 `revision` 题。每组在独立临时项目中读取带 8 KiB 填充的旧版，再写入新版。追问从相同的读写历史开始，只提供 `read_file` 和 `read_snapshot`，每组一轮，限 3 步、3 分钟。只统计追问 Run，前置读写用于固定初始条件。

```sh
go test -count=1 -v -run '^TestRevisionBaseline$' ./examples/coding
```

完整历史一次模型调用即可回答。局部恢复多一次模型调用和一次快照读取，只取回旧版示例行。两者都须正常结束且逐字答对两条记录。丢弃旧值、只答新版和顺序颠倒也都正常结束，但应在 `output_equals` 被判失败。预设模型没有报告 Token，这组结果只说明判据能区分答案。

### 按会话取回旧版

[窗口示例](window_test.go)让预设模型在独立项目中实际执行读写，下一轮以只读工具恢复相同会话的历史。只处理来自首轮的 `parser.go` 读取。应用从可信的 `Session.History()` 取出原始轮次，核对结果位置、调用和正文，在返回替换标记前将原文交给[私有快照存储](scoped_snapshot_test.go)。这里首轮从请求下标 0 开始。处理多轮或先过滤消息时，需要另行维护请求下标和原始轮次内下标的对应关系。

每个授权会话单独创建存储和工具。不要跨会话复用绑定了该工具的 Agent。随机引用绑定 Run ID 和结果位置，重复准备时校验调用 ID 和正文。模型只能给出 `ref`，可附加字面关键词或从 1 开始的行号范围，不能指定会话、路径或来源轮次。无选择器时请求整段，局部读取保留原始行尾。返回上限为 256 字节，超限须缩小范围。跨会话、未知和已撤销引用统一报不可用，不读磁盘或重放旧操作。示例用显式撤销模拟到期，保留来源记录以防再次准备时恢复引用。撤销不会删除已交付的会话历史。跨进程部署还需应用自行保存授权信息、原文和到期状态。

```sh
go test -count=1 -v -run '^Test(RevisionWindow|ScopedSnapshot.*)$' ./examples/coding
```

三组分别验证保留完整历史、丢弃旧值、按需取回。统计从首轮读写到回答追问的所有模型请求，另列追问部分。窗口组的追问包含取回后再次发送的请求。三组都未使用摘要模型，无服务端用量，不能由 JSON 字节推算 Token 收益。

### 预算、窗口和重复提示的组合验证

[`TestCombinedPolicies`](combined_test.go) 使用公开 SDK 接口和 [本地 Chat Completions 接收端](combined_http_test.go)，无需模型密钥。在仓库根目录运行第一条命令可用本机 Go 执行固定修复。第二条将公开测试和独立验收放入隔离容器，需要 Docker 和已有的 `golang:1.25-alpine` 镜像。

```sh
go test -count=1 -v -run '^TestCombinedPolicies$' ./examples/coding
REINS_TEST_DOCKER=1 go test -count=1 -v -run '^TestCombinedPolicies$' ./examples/coding
```

每组从单独的临时项目开始。预设模型读取带旧示例的 `parser.go` 和 401 行合成日志，申请写入固定修复。审批前核对磁盘仍为旧版，在空 Session 中领取文件检查点后只写一次。公开 Go 测试在相同源文件上实际执行三次。首轮使用 18 KiB 的软窗口，预留 1 KiB。首次使用日志时保留全文，即使该批最新结果已经超过目标。写入后只保留首尾和第 201 行错误，提示策略仍能看到完整工具结果。追问时改用严格窗口，旧版文件正文替换为会话内引用。

本地服务每次固定报告 8 个输入和 2 个输出 Token。两组的前 6 个 HTTP 请求逐字节相同。上限 70 时第 7 次请求收到一次重复提示并返回总结。上限 60 时，第 3 次测试完成后以 `token_limit` 结束，保留该批工具结果。两组随后均以新预算追问，只允许执行一次 `read_snapshot`，从实际取回的旧示例行和写入参数中提取两版记录。最终重新运行 `TestCSV` 和 `TestCompatibility` 检查磁盘产物。固定用量只用于验证调度边界，不能衡量真实模型的效率。

### 上下文压缩对比

[上下文实验](../../docs/context-compression.md)比较完整保留、按批次裁剪、改写后裁剪、两种全文恢复提示和局部恢复。后三组在成功改写且新版全文仍可见时将旧正文换成引用。模型可用 [`read_snapshot`](recovery_test.go) 取回本次运行的旧版。

`recoverable` 和 `conditional` 都返回全文，后者提示仅在任务需要旧版信息时取回。`partial` 沿用这个条件，要求模型指定关键词或行号范围。离线对照覆盖 CSV 修复、只读追问和改写前后对照，配套测试验证[两种全文提示](snapshot_test.go)和[局部恢复的选择范围](partial_test.go)。

```sh
go test -count=1 -v -run '^Test(OmitOldReads|OmitReplacedReads|ReadSnapshots.*|PartialSnapshot.*|ContextCompression)$' ./examples/coding
```

使用百炼的步骤和请求上限见[复测方法](../../docs/context-compression.md#复测方法)。

## 离线比较两份实验

从仓库根目录运行。第一条 Go 命令执行两个预设修复并保存结果。第二条只读取本地索引和归档，向 stdout 输出 JSON，无需模型、Docker 或临时测试项目。

```sh
out=$(mktemp -d)
go run ./examples/coding -out "$out"
go run ./examples/coding -compare "$out"/experiments/compatible-*.json "$out"/experiments/regression-*.json
```

每份 `experiments/<实验 ID>.json` 声明用例、必选检查、配置版本和固定条件版本，通过 Run ID 指向上一级目录的 `<RunID>.json`。重复使用同一目录时，改用命令打印的两个具体 `experiment` 路径，先传基线，再传候选。移动时保留目录结构。

- `Totals.Regressed` 为 1。`Cases[0].Checks` 中的 `TestCompatibility` 从 `pass` 变为 `fail`，两侧的 `RunID` 可以定位原始记录。交换索引顺序后，`Totals.Improved` 为 1。
- `instruction` 缺少证据，属于诊断项。两项必选检查已经足够判断结果。此例没有双方都通过的用例，`Metrics` 各项配对数均为 0，均值为 `null`。逐例耗时仍在两侧的 `Summary` 中。
- 默认比较成功即正常退出，包括发现回归时。同一实验、计划冲突、文件损坏或归属不符会报错。`-compare` 不能与 `-live` 或 `-out` 同用。

在 Run 启动前中断时，索引可能只有用例计划。启动后即使模型出错，索引也会关联已保存的 Trace。缺少评测报告时，本例显示 `inconclusive`。预设运行和 Docker 实跑使用不同的固定条件版本，不能混合比较。

### 用同一份归档查看调用树和评分

使用 Go 1.26+ 时，可沿用上面的 `out` 目录，先在仓库根目录运行集成示例的离线模式。首次运行可能需要下载依赖。示例只读取预设的 `csv-v1` 索引和对应的 Run 文件，不重跑 Agent，也不连接平台。

```sh
(cd integrations && go run ./examples/csv -mode offline "$out"/experiments/*.json)
```

预期两条结果分别包含 `outcome=pass` 和 `outcome=fail`。要查看调用树，可按 [Collector 指南](../../docs/integrations/opentelemetry.md#本地验收)配置接收端。要对比检查分和任务分，可按 [Langfuse 指南](../../docs/integrations/langfuse.md#本机复现)创建实验。沿用现有归档时跳过指南中重新设置 `out` 和生成归档的步骤。同一 Run 在同一个 Langfuse 项目中只上传一次 Trace，后续补分用 `-mode scores`。

### 用退出码拦截回归

在 `-compare` 后加上 `-gate`，要求每个用例都能判定且候选通过所有必选检查。沿用上面的 `out` 目录，先构建二进制，以便 CI 直接读取程序的退出码。以下命令使用故意损坏兼容性的候选，预期返回 1。

```sh
go build -o "$out/coding" ./examples/coding
"$out/coding" -compare -gate "$out"/experiments/compatible-*.json "$out"/experiments/regression-*.json
```

| 退出码 | 含义 |
| --- | --- |
| `0` | 每例均为 `both_passed` 或 `improved` |
| `1` | 有回归、双方都失败或无法判定，包括任一侧缺少报告 |
| `2` | 调用方式错误、存档损坏、实验不兼容或报告输出失败 |

前两种结果都在 stdout 输出与普通比较相同的 [JSON 报告](../../docs/experiments.md#比较报告)。CI 可保存报告并检查 `Cases[].Checks`，错误提示写到 stderr。退出码 2 时不要使用输出作为判定依据。

应用用两份索引中一致的 `Cases[].Required` 指定验收条件。CSV 示例要求 `TestCSV` 和 `TestCompatibility` 通过。`instruction` 是诊断项，缺少证据不阻止通过。检查只读已有报告，不会重放模型或工具，也不会执行归档中的代码。

### 在 CI 中运行离线检查

[GitHub Actions 工作流](../../.github/workflows/offline.yml)在拉取请求和推送到 `main` 时，分别用 Go 1.22.x 和最新稳定版对根模块运行 `go test ./...` 和 `go vet ./...`。稳定版额外运行 `GOFLAGS=-race go test ./...` 和[CSV 离线回归检查](../../scripts/check-offline.sh)。[集成模块单独验证](../../docs/development.md#验证集成模块)。本地运行回归脚本只需 Bash 和 Go 1.22 或更高版本。

```sh
bash scripts/check-offline.sh > comparison.json
```

脚本禁用 Go 模块下载，用预设模型在临时目录生成两份新的 CSV 修复归档，运行真实 Go 测试。先将当前 `compatible` 与[固定基线](../../scripts/testdata/csv-v1/experiments/baseline.json)比较，再验证故意损坏兼容性的 `regression` 恰好被退出码 1 拦下。任一步骤异常都会导致脚本失败。stdout 只输出当前候选的 JSON 比较，进度与错误写入 stderr。脚本结束时删除临时归档。回归样本被正确拒绝是预期结果。

基线来自一次通过独立验收的 `csv-v1` 预设运行，只保留实验索引、关联标识和两项必选检查的结论，不包含模型输入、源码、测试正文或性能数据。更新验收标准时，同时调整[实验计划](experiment.go)和独立检查，再用确认通过的新记录建立对应版本的基线。日常 CI 不会重写基线。

## 排查失败

指定 `-out` 后，按命令打印的 `archive` 路径打开对应的 `<RunID>.json`。先看 `Report.Results` 与 `Report.Errors`，再看 `Input.Trace.Steps` 中各步的请求尝试和工具状态。在 `regression` 组，第一次超时已恢复。查看 `Input.Evidence` 中的 `TestCompatibility` 输出，再对照 `Source`，可以确认修复漏掉了空行分支。

[`first_model_call`](acceptance.go) 在首次请求成功或首次超时后重试一次成功时通过。请求成功后，回复仍可能未通过校验。例如归档只留下首次超时，但模型调用还有 `length` 结束原因，说明收到过截断的回复，缺少重试记录时只能判为证据不足。若重试仍有错误类别，即使状态字段丢失也能判定重试失败。此项不影响两项 CSV 测试的判定。更多对照见[归档测试](acceptance_test.go)。

默认 Trace 不含模型输入，因此 `instruction` 检查给出 `insufficient_evidence`。指定 `-out` 后，归档还包含合成任务、最终示例源码与测试报告，分享前应检查其内容。

## 用百炼上的 DeepSeek 实跑

`-live` 显式启用一次计费运行。模型为 `deepseek-v4.1-flash-1214`，通过百炼北京地域的 [Chat Completions 接口](https://help.aliyun.com/zh/model-studio/deepseek-api)接入。准备该地域有权限的 `DASHSCOPE_API_KEY` 环境变量和本地 Docker 服务。默认的 `go test ./...` 和示例命令都不会请求模型。

```sh
docker pull golang:1.25-alpine
REINS_TEST_DOCKER=1 go test -count=1 -run '^TestIsolatedFixture$' ./examples/coding
REINS_TEST_DOCKER=1 go test -count=1 -v -run '^TestIsolatedCache$' ./examples/coding
go run ./examples/coding -live -out "$(mktemp -d)"
```

应用只向模型提供合成任务、工具说明和示例项目的工具结果。模型只能查询两个 Go 文件、替换 `parser.go` 和执行固定测试命令。模型生成的代码和独立测试都在无网络、非 root、限制资源的临时容器中运行。容器只读挂载项目，写入临时文件系统，不传入模型密钥。容器启动失败时不会改用宿主机执行模型代码。

首次请求前，应用在同一隔离配置下验证 Docker 服务、本地镜像、工具链和项目挂载。预检失败时不发送模型请求。运行中如果测试环境失效，应用停止继续请求模型。编译错误、候选程序启动失败和测试断言失败则分别反馈，允许模型继续修复。

一次运行最多 8 步，整个命令有 5 分钟的上下文期限。实际步骤和用量取决于模型。运行正常结束且两项独立测试均通过时命令成功退出。单次通过只表明该模型在这次任务中生成了符合两项测试的修复。

### Docker 编译缓存

`-live` 首次使用本地镜像时，在独立容器里编译内嵌的原始公开项目和 `encoding/csv`，把编译缓存归档到 `os.UserCacheDir()/reins/coding/`。本机测试约占 51 MiB。缓存名包含构建配置版本和本地镜像 ID，该 ID 对应具体工具链与架构。缓存不可用时仍在容器内冷编译。普通离线示例不使用 Docker，也不写此缓存。

每次公开测试和独立验收都启动新容器，只读挂载归档，解包到本次独占的 tmpfs。模型生成的代码、兼容性测试和测试执行后的缓存都不会写入该归档。保留 `-count=1`，每次重新执行测试。上面的 `TestIsolatedCache` 在测试临时目录中分别验证正确修复和回归修复，不需要模型密钥。
