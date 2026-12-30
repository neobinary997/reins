# Reins v0.2.0 实施计划与验收清单

**目标**　开发者可以把一次 Reins 运行导出到标准 OpenTelemetry Collector，也可以直接在 Langfuse 查看调用树、独立评测结果和两组实验的逐例差异。断开平台后，原有执行、离线重评和 CI 回归检查仍然可用。

**状态**　[v0.2.0 已发布](https://github.com/neobinary997/reins/releases/tag/v0.2.0)，[两个模块的远程安装](#发布与远程安装验收)均已验证。安装方式见[发布说明](releases/v0.2.0.md#安装发布版本)。调研基线为 `23ae9714c2775288931c3835d67f859227764c79`。实施起点与调研基线一致，工作区仅有本计划。

## 实施起点与复验

M1 至 M5 已完成本地验收。复验可从仓库根目录运行下面的基线命令，再按 M5 记录启动本地服务。原实施顺序如下。

1. 读 [AGENTS.md](../AGENTS.md)、[架构原则](principles.md)、[包与目录](design.md#包与目录)、[验证与提交](development.md#验证与提交)。运行 `git status --short` 和 `git rev-parse HEAD`，记录实施起点。
2. 先在根目录执行下方基线命令。用预设模型生成两份本地 CSV 归档，记录归档位置。无需模型密钥或真实模型请求。基线异常先单独记录，不能把环境故障当作兼容性回归。
3. 从 M1 的包外用例和本地接收端测试开始。先证明一条完整 Trace 可以导出，再接入 Langfuse。按 M1 → M5 推进，每个独立小任务验证后单独提交，更新本页进度和证据。外部联调受阻时，继续可独立验证的工作，保留待验项。

```sh
go test ./...
go vet ./...
bash scripts/check-offline.sh
out="$(mktemp -d)"
go run ./examples/coding -out "$out"
go run ./examples/coding -compare "$out"/experiments/compatible-*.json "$out"/experiments/regression-*.json
```

| 阶段 | 交付物 | 通过条件 | 进度 |
| --- | --- | --- | --- |
| M1 | 通用 OTLP 导出器 | 标准 Collector 还原调用树，重试、用量和错误不失真 | 已通过 |
| M2 | Langfuse Trace 适配 | 本地实例可查完整执行过程，默认无正文 | 已通过 |
| M3 | Langfuse Scores | 检查结果正确关联，可独立补传，不重复计分 | 已通过 |
| M4 | Langfuse Experiments | 两组配置按相同用例对齐，多轮不覆盖 | 已通过 |
| M5 | 示例、CI、文档与发布准备 | 从干净环境复现 CSV 回归，验证两个 Go 模块 | 已通过 |

每阶段记录提交、工具与服务版本、复现命令、预期与实际、未覆盖项。标明证据来自单测、真实 Collector、真实 Langfuse API 还是 UI。不得把模拟响应写成真实平台验证。

## 版本边界

- 保留 [Trace v1](design.md#trace-v1)、[评测报告](../eval/eval.go)和[批次归档](../batch/archive.go)的格式和语义。无须修改 Agent Loop、会话或审批流程。OpenTelemetry 负责对外传输，Langfuse 负责展示和实验组织，Reins 负责本地判断和回归门禁。
- 在仓库内新增独立模块 `github.com/neobinary997/reins/integrations`。通用入口放 `integrations/otel`，专属配置、属性和评分放 `integrations/langfuse`。共享的转换与发送代码有实际复用后再放入子模块的 `internal`。专属适配器使用通用转换逻辑，反向依赖禁止。
- 根模块保留 Go 1.22 和仅标准库依赖。子模块优先依赖已发布且满足要求的最低 Reins 版本，显式记录 OTel 依赖所需 Go 版本。联调当前源码可临时使用工作区文件，发布配置不能依赖本机路径。根模块示例不反向导入子模块。
- 首版仅支持终态 Trace 的显式同步导出、评分补传和本地数据集实验。暂缓运行中实时上报、Metrics、Logs、Dataset 双向同步、其他平台专属适配和后台队列。通用兼容范围限定为 OTLP/HTTP Protobuf traces，不承诺完整 OTel SDK 插桩或所有后端的专属展示。

### 调用入口

实际签名和示例见 [OTLP](integrations/opentelemetry.md) 和 [Langfuse](integrations/langfuse.md)。导出 API 使用独立的 `context.Context`，调用方决定期限。Run 已取消时仍能用另一个有期限的上下文导出终态记录。

| 入口 | 输入和预期效果 |
| --- | --- |
| `otel.New`、`Export(ctx, run)` | 显式配置完整 traces URL、服务名和 HTTP 客户端，导出一条 `trace.Run` |
| `langfuse.New`、`NewFromEnv`、`ExportTrace(ctx, run)` | 显式配置或主动读取环境，导出独立 Trace |
| `ExportReport(ctx, report, ...)` | 上传已有检查结果，支持指定评测版本。只有另有明确任务结论时才上传任务分 |
| `ExportBatch(ctx, result)` | 处理含完整 Trace 的 `batch.Result`，按轮组织实验，返回逐样本、逐阶段结果 |

调用方选择独立 Trace 或实验导出路径。实验属性在第一次发送时就要齐备，不能先发普通 Trace 再假定重复发送能修改实验归属。仅补评分时不重发 Trace。

### 各阶段共同约束

| 边界 | 实现与核验方式 |
| --- | --- |
| 无隐式副作用 | 未显式调用导出器时零网络请求。不注册全局 provider，不改变应用现有采样、传播或日志配置。转换前后对比原始输入，导出成功或失败都不能修改它 |
| 最小披露 | 从零构造允许字段。默认只发必要 ID、审核过的名称、时序、状态、用量和检查结论。正文、源码、参数、工具输出、证据、路径、URL、错误原文、判定理由和任意 Metadata 均不透传。本地开启采集不等于授权外发。用户可控名称和标识允许映射为安全别名，敏感值禁止进入请求头、资源属性或日志 |
| 失败隔离 | 配置错误或输入归属冲突在网络前拒绝。同步返回可分类错误，保留取消与超时原因。限制响应大小、关闭响应体、禁止跨地址转发凭证。首版不自动重试。超时后结果可能未知，不能承诺恰好一次写入 |
| 部分成功 | 区分已接收、拒收、结果未知、未尝试和警告。保留可安全重试的粒度。若协议只报告拒收数量，不猜测具体失败 Span。局部失败不能覆盖已确认的成绩或改变 Run 错误、任务结论和原有 CI 退出码 |
| 负面测试 | 给输入、输出、工具参数、错误、源码、评测理由和元数据分别植入唯一合成标记。解码所有发出的 Protobuf 和 JSON，检查属性、事件、请求头、返回错误及日志。认证密钥只允许出现在目标请求的认证头 |

## M1　通用 OpenTelemetry 导出器

**验证记录**　提交 6777463。Go 1.27.5 darwin/arm64，根模块 Go 1.22 未改。子模块 Go 1.26，使用 Reins v0.1.0、OTLP proto v1.12.0 和 GenAI semconv v1.37.0 的模型名、工具名及双向 Token 属性。起始基线命令全部通过（沙箱最初不能写 Go 缓存，获准重跑）。归档位于 `$TMPDIR/tmp.ZXYyClkcBE`，Run 为 `b2d46f8732a09ead68b9b7340dbabd20` 和 `ad048dac70989da253dae6006b90d0e8`，只有 TestCompatibility 回归。

本机 Collector 0.140.0 使用 [debug 配置](../integrations/testdata/collector.yaml)。在子模块设置 REINS_CSV_RUN 指向第一份 Run JSON、REINS_OTLP_ENDPOINT 为 http://127.0.0.1:14318/v1/traces，执行 `go test -v -run TestCollectorCSV ./otel`。解码断言全部时间和父链，debug 输出为 1/4/4/5/4，根 f4a6a04fc1147df9，首步模型 9f7303070910b7b0 下两个请求分别为 timeout、成功，末步 stop。无转发。其余错误注入及审批生命周期由本地测试验证。缺失时间的子记录降级为最近有时间祖先的事件或计数，返回诊断。

**输入**　[记录结构](../trace/trace.go)、[用量汇总](../trace/summary.go)、[事件](../trace/event.go)、[审批恢复](checkpoints.md#事件与-trace)。以终态记录为准，启动事件可能早于最后一次取消检查。

### 实施任务

- [x] 建立子模块、包外最小示例和本地 HTTP 测试接收端。版本固定后提交 `go.mod`、`go.sum`，检查根模块依赖未变。
- [x] 先实现无网络转换，再接 HTTP 发送。优先使用官方 OTLP Protobuf 类型构造 `ExportTraceServiceRequest`，发送到完整的 `/v1/traces` 地址，使用 `application/x-protobuf`。这样可以保留历史 ID、时间戳和响应细节。验证所选库不会隐式重试或吞掉部分拒收。
- [x] 校验版本、非空 Run ID、终态、时间顺序、父子归属和 ID 唯一性。合法的非全零 16 字节十六进制 Run ID 直接复用。其余历史 ID 用固定命名空间和确定性映射，Span ID 使用 Run、记录类型和唯一记录路径生成非零 8 字节值。固定编码与测试向量，处理大小写别名和冲突，不使用随机补值。
- [x] 旧记录缺少非关键字段时保留可验证事实并给出诊断。缺少根时间或有矛盾的父子绑定时拒绝导出。缺时间的子操作不伪造耗时，使用父级计数或事件表达。明确记录降级范围，不能静默丢失。
- [x] 解析 OTLP 成功、部分拒收、仅警告、错误状态、截断或非法响应。对 HTTP 200 也检查 `partial_success`。初版一条 Run 一个请求，遇到大小限制返回明确错误。

| 记录 | 父级与表达 | 必须保留的语义 |
| --- | --- | --- |
| Run | 独立根 Span | 原始起止时间、状态和 StopReason。暂停无结束时间，待恢复后的终态一次导出 |
| Step | Run 下的 Span | 步骤序号。取消前尚未调度模型时不伪造调用 |
| ModelCall | Step 下的模型 Span | 模型名、结束原因和调用级用量。重试不增加逻辑调用数 |
| Attempt | ModelCall 下的普通子 Span | 可观测请求的序号、提供方、状态和错误类别。缺失时不凭空补一次 |
| ToolCall | Step 下的工具 Span 或请求事件 | 只有非零 `StartedAt` 才表示启动。保留审批、结果来源、拒绝、未执行与结果未知的区别 |

用量按逻辑模型调用汇总可见 Attempt，包含失败尝试。标准 `gen_ai.usage.input_tokens` 和 `gen_ai.usage.output_tokens` 仅在对应方向完整时填入模型 Span。未知不能填零，已知零必须保留。部分小计和完整度用 `reins.*` 表达，Run 汇总对照 `Run.Summary()`，父子层不得重复计费。若仅有 Run 层面的缺口，保留完整单次调用事实，同时标明整次运行不完整。

### 验收

- [x] CSV 单次运行解析出 1 个根、4 个 Step、4 个 ModelCall、5 个 Attempt 和 4 个实际工具调用。第一步两次请求先超时后成功，父级调用成功。核对完整父链、实际时间和结束原因。
- [x] 合成测试覆盖用量缺失、显式零、单方向未知、失败后重试、溢出及旧记录缺序号。审批拒绝、启动前取消、执行中取消、暂停后恢复均能区分。等待审批不增加步骤或用量。
- [x] 同一份历史 JSON 在独立进程中导出的 ID 一致。错配 RunID、重复记录、非法时间和暂停快照不发请求。用计数器证明导出不调用模型或工具。
- [x] 本地接收端分别返回全成功、部分拒收、仅警告、401、429、5xx、损坏响应和阻塞超时，断言错误类别、调用次数及无泄露。另用固定版本真实 Collector 的 OTLP HTTP 接收端和 debug exporter 核对调用树，保存脱敏摘要。

参考 [OTLP 规范](https://opentelemetry.io/docs/specs/otlp/)、[GenAI Span 约定](https://opentelemetry.io/docs/specs/semconv/gen-ai/gen-ai-spans/)。记录采用的语义约定版本，避免依赖升级静默改变属性名。

## M2　Langfuse 执行轨迹

**验证记录**　提交 4bc026a。Docker 29.8.2，使用 [隔离脚本](../integrations/testdata/langfuse.sh) 启动 OSS 4.107.0，OpenAPI 4。加载临时 client.env，设置 REINS_LANGFUSE_LIVE=1 和 REINS_CSV_RUN 后在子模块执行 `go test -count=1 -run TestLiveTrace -v ./langfuse`。为避免重复写入，每次使用新的合成 Run ID。Observations v2 回读 3734dc7b843f148db1af4d69d6c872d3 与 57a76f3e9f2e92a8965c9bcff36f607f，各 1 agent、4 generation、9 span、4 tool、1 次请求错误，父链正确。前者用量空，后者输入 10、输出 15，UI 显示 25 tokens 和失败重试。开启合成正文后平台无输入输出，Web/Worker 日志标记计数为零。非空请求实际返回 JSON 队列凭据，重复发送会出现重复观测。只验证自托管 Bearer，未验证 Cloud。停服后的完整离线复验见 M5。

### 实施任务

- [x] 首先选定能支持计划功能的 Langfuse v4 实例，记录镜像版本、部署方式和公开 API 版本。优先本地隔离项目，使用合成数据。检查 Cloud 与自部署的认证差异，只声明实测范围。
- [x] 实现显式配置和环境变量入口。读取 `LANGFUSE_BASE_URL`、`LANGFUSE_PROJECT_ID`、`LANGFUSE_SECRET_KEY`。缺少任一必要值即返回配置错误，不回退到默认云地址。校验地址，远程默认 HTTPS，保留自部署代理路径前缀。
- [x] 按[官方 OTLP 接入指南](https://langfuse.com/integrations/native/opentelemetry)发送到 `/api/public/otel/v1/traces`。v4 使用 Bearer 密钥、`langfuse-project-id` 和 `x-langfuse-ingestion-version: 4`。不同版本只在已有实测需求时增加适配。
- [x] 在通用 Span 上增加 Langfuse 专属类型。依次映射为 agent、span、generation、span、tool。需检索和聚合的安全属性传播至相关子 Span。禁止把原始用户输入或项目内容塞入 Baggage。
- [x] 增加显式启用的本地联调入口和部署说明。测试失败只清理本次创建的资源，避免干扰已有实例、卷和项目。

### 验收

- [x] 模拟端验证路径前缀、尾斜杠、请求头、缺配置、无效密钥、重定向和超时。相同 Trace 通过 M1 与 M2 导出时 ID、父链、时间和状态一致。通用路径没有 Langfuse 专属属性。
- [x] 在实际实例按 Trace ID 检索 CSV 的完整调用树。UI 显示 4 个逻辑模型调用和一次失败后成功的重试，工具不被归为模型调用。预设 CSV 没有 Token 数，另用具有已知用量的合成记录核对平台总数及未知值。
- [x] 开启本地正文采集再导出，核对网络负载、平台详情和错误日志均无合成敏感标记。停掉接收端后，原有 Run、归档及离线比较照常可用。

## M3　评分同步与历史补传

**验证记录**　提交 98c62c9。4.107.0 实例的 /api/openapi.yaml 指明 POST /api/public/scores 使用数组，202 为异步接收，207 只保证计数和消息。同一 ID 更新还必须复用 timestamp。固定使用原 Run 结束时间（毫秒），报告单传须显式传同一时间。每请求一分避免猜测拒收对象，不发送理由。相同版本更新已列出的成绩，省略项不动。分名使用固定前缀和最多 128 字符别名或摘要。

沿用 M2 环境执行 `go test -count=1 -run TestLiveScores -v ./langfuse`。使用 compatible 磁盘报告，v3/scores 按 Trace 查询并比对每个 ID、关联和值。v1 首次 5 条，重复仍 5 条，v2 后 10 条。检查错误、诊断证据不足、部分拒收及超时通过本地测试。根模块 TestCodingAgent 复验正反例及缺失和损坏证据。

### 实施任务

- [x] 按 [Scores API](https://langfuse.com/docs/evaluation/evaluation-methods/scores-via-sdk) 和目标实例的 API 规范核对 `POST /api/public/scores`、认证、数组请求体、返回项与长度限制。直接从 `eval.Report` 生成评分，沿用 M1 的 Trace ID 规则。禁止重评或重新执行作为上传的隐式步骤。
- [x] 对每个检查生成一个分类分。使用独立命名空间区分检查和任务级成绩。校验 RunID、CaseID、检查名、别名冲突、重复结果和结果与错误重名。若同时提供索引或 Trace，先核验其归属。
- [x] 评分 ID 由稳定的 Run 标识、评分层级、检查名及评测版本确定。相同输入重传沿用 ID，规则变更显式换版本。相同版本内容冲突要有明确的覆盖或拒绝规则，保留原始本地证据。报告缺失或取消导致的部分报告不得清空其余检查。
- [x] 报告独立导出只给检查打分。任务总分从明确的必选规则与 [Experiment.Outcomes](../eval/compare.go) 或有效批次结论取得。保留执行停止原因、检查错误、任务结论三个维度。

| 来源 | 平台表达 | 验收断言 |
| --- | --- | --- |
| `Results` | CATEGORICAL，值为 `pass`、`fail`、`insufficient_evidence` | 各状态独立保留，不发 Reason |
| `Errors` | 同一检查的 CATEGORICAL 值 `check_error` | 归档恢复后即使原始错误为空，仍保留检查错误 |
| 任务结论 | 已知时 BOOLEAN 数值 1 或 0，未知时不生成布尔分 | 诊断项不影响任务总分，不能靠 `completed` 推断成功 |

### 验收

- [x] 对相同 Run 先发 Trace、再从磁盘读报告补分。平台上评分归属正确，调用模型和工具的次数保持不变。重复提交同一报告后，按 ID 回读核对分数数量及值。换评测版本后能区分两份结果。
- [x] 用 CSV 正反例验证两个必选项。再分别移除独立测试证据、损坏报告、保留诊断项证据不足，验证证据不足、检查器异常和任务失败互不混淆。一个必选项明确失败、另一个未知时遵循 Reins 原有判定。
- [x] 模拟一部分评分失败、超时后结果未知及错误 RunID。保留成功项，精确报告可定位的失败项。若只能确认请求级状态，明确标记待核对，不能把 HTTP 接收成功当作平台已可查询。

## M4　批量实验与逐例比较

**验证记录**　提交 66c6f74。自托管 4.107.0，沿用 M2 环境执行 `go test -count=1 -run 'TestInventory|TestLiveExperiments' -v ./langfuse`。真实 batch.Run 的 baseline-d8ba3a57 和 candidate-43d8c3b1 各两轮。experiment-items API 逐个核对 4 个实验的 8 个根、独立 Trace、数据集、用例、脱敏输入输出和任务分。UI 以 baseline 为基准对比 r1，2 个用例均配对，100% → 50%，回归 1 项。batch.Compare 两轮合计 2 次回归、2 次共同通过。归档恢复、错配、缺失、暂停、取消及部分失败由本地测试验证。

### 实施任务

- [x] 对照[批次结果](../batch/result.go)与[实验属性规范](https://langfuse.com/integrations/native/opentelemetry/experiments)。在首次导出前按 `result.Experiment(round)` 取得每轮计划和已验证报告，核对样本的轮次、用例、Run、Trace、报告和计划关联。整批结构矛盾时零发送。
- [x] 每轮对应一个实验，实验 ID 使用该轮 Experiment ID 的稳定映射。显示名包含 Variant、批次短标识及轮次。数据集标识按项目范围和 SuiteRevision 稳定生成，用例标识按数据集和 CaseID 生成。同套题不同 Variant 可对齐，不同版本不能混用。保留完整本地 ID 对照，外发时遵守脱敏约束。
- [x] 每个已启动且有完整终态 Trace 的样本独占一条根 Trace。不要在整批上方再套一个父 Span。所有相关 Span 均带 `langfuse.experiment.id`、`langfuse.experiment.name`、`langfuse.experiment.dataset.id`、`langfuse.experiment.item.id` 和 `langfuse.experiment.item.root_observation_id`。最后一个值等于该条根 Span ID。
- [x] 根输入使用稳定、安全的用例标识，根输出使用明确标注的脱敏结果摘要，验证两版能按同一输入对齐。原始题面、预期答案、模型正文及源码不上传。若目标版本不支持安全摘要展示，记录限制，不能通过放开正文规避。
- [x] 先提交带实验属性的 Trace，再关联评分。对单个样本的发送错误保存阶段和状态，其他有效样本可继续。取消后停止新请求。未启动样本不造 Trace，缺报告样本不造分。输出计划数、发送数、缺失数和失败数，避免平台只显示可见样本造成误读。

| 可用数据 | 允许操作 |
| --- | --- |
| 完整终态 `trace.Run` | 导出独立调用树，也可随经过校验的实验上下文首次导出 |
| `eval.Report` | 向已知 Trace 补分，不能恢复调用树 |
| 运行后的 `batch.Result` | 逐项检查 `SampleResult.Input.Trace`，有完整记录时创建实验 |
| `Archive.Restore()` 的结果 | 默认没有 Input。明确报告缺 Trace，已有平台记录可单独补分。若应用另存完整记录，先核对 RunID 和 CaseID 再组合 |

### 验收

- [x] 两种 Variant、每种两轮、每轮两个用例，全部启动且有完整记录时，平台应有 4 个实验、8 条独立 Trace。重复用例跨轮不会覆盖。同轮两个 Variant 的用例在 UI 可配对，逐项核对回归方向。
- [x] 交换样本顺序、混入其他批次的 Run、重复占用同一用例位置、改变 SuiteRevision。应按标识正确关联或明确拒绝，不能凭数组下标错配。覆盖暂停、未启动、缺 Trace、缺报告、取消和部分发送失败。
- [x] 对比原始批次与恢复后批次，确认归档不能凭空生成 Span。平台的配对覆盖数与通过率按实际分母解释。多轮指标、未知样本和 CI 判定仍以 [batch.Compare](batch.md#跨轮统计比较) 为准。

## M5　端到端验收与交付

**验证记录**　示例和真实回读 6bf3b87，CI c8a943c。复核修复 5186933、608ea5c 覆盖历史失败请求用量、报告和 Trace 计数冲突、无时间记录的错误归属及重定向结果未知，四组反例均先失败再通过。JSON 丢弃单调时钟，故归属检查不比较原报告与读回 Trace 的耗时。最终归档目录为 `$TMPDIR/tmp.QZKpglxHWR`（本机临时文件），执行本页基线命令和 [Collector 示例](integrations/opentelemetry.md#本地验收)、[Langfuse 示例](integrations/langfuse.md#本机复现)。

| 过滤后的 API 回读 | compatible | regression |
| --- | --- | --- |
| 实验索引文件（位于 experiments） | compatible-5f8c866f74dc1dad77d6506043811c99.json | regression-c371f967e718f653382daf022fb0f36d.json |
| Run / Trace ID | f9787e850f29d406007e6479e014bca2 | bc46cc1210d4eb80ae6536aca729856f |
| Langfuse 实验 ID | b6ae1896702d5266a70ebc73ecbf70c6 | 74fbb079dc64c0ae89e0fb963cb6d1db |
| 根 Span ID | 51d57c50efac518f | df1f56e118ea389d |
| Collector Span / Observations v2 | 18 / 18 | 18 / 18 |
| TestCSV / TestCompatibility / 任务 | pass / pass / true | pass / fail / false |

实际 experiment-items 返回相同的 `case-0d0de20caef50ee2fba48416041cb803`。两条运行均 completed，首次请求超时后恢复，instruction 均为 insufficient_evidence。对 compatible 用 -mode scores 重传，TestLiveCSVReadback 确认各 5 个唯一评分 ID，未增加观测。[调用树](integrations/evidence/tree.png) · [CSV 对比](integrations/evidence/csv.png) · [多轮实验](integrations/evidence/multi.png)。错误密钥实测 401/rejected，回环不可达为 ErrTransport/unknown，两个服务日志中合成正文标记均为零，四个归档文件 SHA-256 未变。

已移除临时容器、项目卷和凭证。关闭代理后重跑离线比较，Regressed 为 1，唯一回归 TestCompatibility。门禁正确候选退出 0、回归候选退出 1。Go 1.27.5 两模块 test、vet、race 通过，Go 1.26.0 子模块含 race 通过，go mod verify 和 tidy -diff 通过。仓库外从空模块缓存验证已发布根 v0.1.0 + 子模块源码，以及两个模块均用源码的编译运行。该阶段仅验证本地源码接入。发布版本验证见[发布与远程安装验收](#发布与远程安装验收)。

### 实施任务

- [x] 在子模块内增加可运行示例。复用现有 [CSV 输出](../examples/coding/README.md) 的两个实验索引及各自的 `<RunID>.json`，或者以同一组用例构造等价批次。CSV 索引只包含引用，须从对应文件取 `Input.Trace` 和 `Report`。仅解析必要字段，禁止直接发送整个归档。另用真实 `batch.Run` 的预设模型覆盖多轮入口。
- [x] 交付 `docs/integrations/opentelemetry.md` 和 `docs/integrations/langfuse.md`。写明安装路径、支持的 Go 和服务版本、最小调用、合成数据、环境变量、脱敏默认值、关闭方式、已知限制、排错与清理命令。记录可复现的 Collector 配置和本地 Langfuse 启动方式。
- [x] 在 [CI](../.github/workflows/offline.yml) 保持根模块离线检查，单独运行子模块检查。子模块允许在准备步骤下载固定依赖，测试阶段不依赖外网或服务凭证。真实服务联调显式启用，设置有限的就绪和查询等待时间，超时记录最后可见状态。
- [x] 更新 [设计文档](design.md#包与目录) 的单模块描述、README、CHANGELOG 和版本说明。仅在实测通过后写入支持矩阵。确认子模块版本与根版本的依赖顺序、模块路径和 `integrations/v0.2.0` 标签方案。发布前在仓库外用干净消费模块验证解析和编译，区分源码验证与已发布版本安装验证。

### 最终演示脚本与判定

1. 在仓库根目录运行本页开头的基线命令，使用新的临时输出目录。记录两个索引、两个 RunID 和离线比较结果。确认 `Totals.Regressed = 1`，回归项为 `TestCompatibility`。
2. 启动隔离的 Collector 与 Langfuse，分别验证通用路径和平台路径，避免 Collector 又把同一数据转发到目标项目。通过 M5 示例把两份记录各作为一个实验首次上传，随后按 ID 查询并打开平台对比页。
3. 对照下表逐项核验。保存过滤后的查询结果和必要的脱敏截图，记录服务版本与实际命令。重传其中一份报告，确认没有新建 Trace 或重复评分。
4. 主动制造错误密钥、不可达服务和缺失证据。验证错误分类、零泄露、原始归档不变。关闭平台，重新运行本地比较和 `bash scripts/check-offline.sh`，确认正确候选通过，回归候选被门禁以退出码 1 拒绝。

| 核对项 | compatible | regression |
| --- | --- | --- |
| 最终停止原因 | completed | completed |
| Step / ModelCall / Attempt / 已启动工具 | 4 / 4 / 5 / 4 | 4 / 4 / 5 / 4 |
| 首次模型请求 | 超时后成功 | 超时后成功 |
| TestCSV | pass | pass |
| TestCompatibility | pass | fail |
| 任务布尔成绩 | 1 | 0 |
| 原始源码、模型正文、测试文本 | 不可见 | 不可见 |

### 发布前评审复验

以 `b6ad722` 为基线，逐项复现并修复 7 个问题。用原评审的 7 组独立反例重跑全部通过。以下回归测试已随修复提交，在子模块运行 `GOWORK=off GOPROXY=off go test -count=1 ./otel ./langfuse` 即可复验。

| 变更 | 回归断言 |
| --- | --- |
| 1e8b2c9、6750c1a | TestLegacyReplyUsage 区分丢失成功重试和回复前取消。TestUntimedModelUsage 保留模型事件或父级属性上的小计、已知零及完整性 |
| 7fb6c43、6604b3e | TestReportTraceBinding 拒绝版本和显式父链冲突，允许省略旧记录的父 ID。TestBatchCheckAliases 拒绝跨样本的检查别名冲突，两种错误均零请求 |
| 70ab7a4 | TestBatchMalformedTraceReceipt 注入错误编码的拒收数，3 条 Trace 均为 unknown，评分请求从 4 降到 0。合法空回执仍成功 |
| b94af45、df7a46e | TestToolAfterModel 拒绝早于模型回复的工具请求、开始或结束时间。TestEndpointPorts 校验两个构造器的端口边界 |

**本机真实联调**　按 [Collector 示例](integrations/opentelemetry.md#本地验收)和 [Langfuse 示例](integrations/langfuse.md#本机复现)生成两组新归档，单独用第二组 compatible 记录执行 TestLiveTrace 和 TestLiveScores。调用预设模型，无外部模型请求。本轮通过服务日志和 API 回读验收，未复查 UI 或 Cloud。

- Collector 镜像标签 `0.140.0`，arm64 镜像 ID 前缀 `6852803128c9`，启动日志显示 `service.version=0.140.1`。两条 CSV 各收到 1/4/4/5/4 个 Span，均有一次 timeout。额外用合成历史记录验证，缺重试的模型仅有双向小计 2、完整度为 false，缺结束时间的模型降级为事件，双向小计 0、完整度为 true。
- 自托管 Langfuse 4.107.0 的 Observations v2 和 v3/scores 回读确认，compatible 的 `1081a5622f86fefde2f1c8e27f918365` 和 regression 的 `6f34f799d5f7e06e135ca511f40b209a` 各有 18 个观测、5 条评分。实验用例 ID 均为 `0d0de20caef50ee2fba48416041cb803`。TestCompatibility 从 pass 变为 fail，任务分从 true 变为 false。另验 4 个库存实验的 8 条 Trace、未知用量及已知用量 10 输入 / 15 输出。
- e58669b 的 TestLiveScores 对 `12acbf2a0c5fadf0dc676d1e45287903` 原位更新 v1 的 instruction，读到 insufficient_evidence → pass，评分仍为 5 条。提交原报告为 v2 后读到 10 个唯一 ID，v1 保留 pass，v2 为 insufficient_evidence，两版任务分均为 true。
- 错误密钥返回 401/rejected。Web 和 Worker 日志未匹配到合成标记。已移除本次容器、项目卷和凭证，8 个归档及索引文件校验和未变。停服后离线比较输出逐字节一致，`bash scripts/check-offline.sh` 通过。
- Go 1.27.5 两个模块及 Go 1.26.0 子模块的 test、vet、race 通过。子模块 `go mod verify` 和 `go mod tidy -diff` 通过。

### 发布与远程安装验收

2026-12-30，[提交 d51e627](https://github.com/neobinary997/reins/commit/d51e62730c0e81c1f29d1aa8c593a8bc1f81f5c3) 的 [GitHub Actions](https://github.com/neobinary997/reins/actions/runs/52774294748) 全部通过。根模块覆盖 Go 1.22.x 和 stable，子模块覆盖 Go 1.26.x 和 stable。根标签 `v0.2.0` 和子模块标签 `integrations/v0.2.0` 均指向该提交。

使用 Go 1.27.5，在仓库外创建两个独立项目，分别使用空的 `GOMODCACHE` 和 `GOCACHE`，设置 `GOWORK=off`，按[安装发布版本](releases/v0.2.0.md#安装发布版本)执行 `go get`。两个项目都通过 `go mod verify`，随后以 `GOPROXY=off go build -mod=readonly` 编译并运行。用 `go list -m` 和 `go version -m` 核对模块选择和二进制依赖。

| 安装方式 | 解析结果 | 运行结果 |
| --- | --- | --- |
| 仅核心 SDK | `reins v0.2.0`，无本地替换 | 导入根包并引用 `reins.New` 的程序正常退出 |
| 核心 SDK 与集成模块 | 两个模块均为 `v0.2.0`，无本地替换 | OTLP 和 Langfuse 客户端均初始化成功 |

远程安装验证没有发送 Trace 或评分。真实服务回读见[发布前评审复验](#发布前评审复验)。

### 每次交付前的检查

根目录的 `go test ./...` 不会自动进入嵌套模块。分别执行以下命令，按改动范围补充竞态测试。子模块命令须在 M1 建立后执行。

```sh
go test ./...
go vet ./...
bash scripts/check-offline.sh
(
  cd integrations || exit 1
  GOWORK=off go test ./...
  GOWORK=off go vet ./...
  GOWORK=off GOFLAGS=-race go test ./...
)
git diff --check
```

交接时记录已完成的最后一步、下一条可执行命令、失败或未验证场景，以及提交范围。缺少真实服务、版本不匹配或平台未能正确展示时，将对应项保留为待验。不得用离线模拟、单个 HTTP 成功码或未执行的测试替代验收。
