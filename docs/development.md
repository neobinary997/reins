# 开发与验证

## 实现约定

先确定这次改动要验证的可观察行为，按需查阅[执行模型](design.md#执行模型)、[会话](design.md#多轮会话如何衔接)、[Trace v1](design.md#trace-v1) 和[首版验收标准](design.md#第一阶段验收标准)。若有意改变既有契约，同步更新设计记录、受影响的示例和测试，说明对旧调用方或历史 Trace 的影响。

- 新增公开能力时，先从包外写出最短的调用路径。用带 `Output` 的 Go 示例固定默认用法，用测试覆盖失败和中断。新增可选策略时保留原来的示例一起跑，确认旧调用方仍能按原方式使用。参见 [Run](../example_test.go) 和 [RunWith](../run_example_test.go)。
- 跨包改动先找出数据的生产者、持有者和消费者。例如给 Trace 增加指针或切片时，连同 [Clone](../trace/clone.go)、[汇总](../trace/summary.go)和[旧记录评测](../eval/checks_test.go)一起检查，明确字段缺失时哪些判断仍然成立。
- 根模块 `github.com/neobinary997/reins` 保持 Go 1.22 和标准库依赖。OpenTelemetry 和 Langfuse 的适配代码放在独立的 [integrations 模块](../integrations/go.mod)。按[包与目录](design.md#包与目录)选择代码归属。执行行为测试放在 `internal/loop`，通过根包的公开 API 验证。会话测试与公开示例保留在根包。
- 根目录的 `go test ./...` 包含[包依赖检查](../architecture_test.go)。它核对设计表中根模块各 SDK 包的模块内直接依赖，排除测试导入和示例应用。新增根模块 SDK 包或调整依赖方向时，同步更新设计表和允许列表。
- 可能阻塞的操作显式传递 `context.Context`。保留可用 `errors.Is` 或 `errors.As` 判断的错误原因。运行已开始时，即使出错也要交还已有结果和 Trace。

### 验证包依赖

单独运行 `go test -run '^TestSDKDirectDependencies$' .`。检查器调用一次 `go list` 读取生产包的直接导入。只传给 `go test` 的构建参数不会传给子进程。特殊构建统一用 `GOFLAGS`，例如 `GOFLAGS="-tags=custom -race" go test ./...`。使用覆盖层时加 `-count=1`，防止原路径上的替换文件更新后沿用缓存。

```sh
GOFLAGS="-overlay=/tmp/overlay.json -tags=custom" go test -count=1 -run '^TestSDKDirectDependencies$' .
```

修改检查器或升级 Go 时，运行 `GOFLAGS=-tags=archtest go test -count=1 -run '^TestSDKDependencyBuildContext$' .`。这组[回归测试](../architecture_regression_test.go)会在临时模块中启动多个 Go 进程，默认跳过。

### 验证集成模块

根目录的 `go test ./...` 不进入 `integrations`。在仓库根目录使用 Go 1.26+ 运行以下命令。首次准备依赖需要网络，默认测试只使用本地接收端和合成数据。

```sh
(
  set -e
  cd integrations
  export GOWORK=off
  go mod download
  go mod verify
  export GOPROXY=off
  go test ./...
  go vet ./...
  go test -race ./...
)
```

[CI](../.github/workflows/offline.yml) 用 Go 1.26.x 和 stable 分别检查子模块。上述命令使用子模块声明的已发布根模块版本。跨模块改动可另行[联调两份本地源码](releases/v0.2.0.md#使用源码)。真实服务验收按需执行 [Collector 示例](integrations/opentelemetry.md#本地验收)和 [Langfuse 示例](integrations/langfuse.md#本机复现)。

## 执行行为测试

默认离线运行，使用预设模型、可控工具和临时目录。只用合成或脱敏数据，避免提交真实对话、凭证和工具输出。按本次改动选择相关场景，优先复用表中的测试。

| 改动 | 怎样暴露问题 | 要核对的结果 |
| --- | --- | --- |
| 多轮工具调用 | 按 `b`、`a` 的顺序发起两个请求，让下一轮使用实际工具结果 | [TestToolLoop](../internal/loop/run_test.go) 核对执行顺序、配对和历史。按轮次返回固定答案会掩盖结果丢失 |
| 回调与快照 | 既改回调收到的嵌套数据，也通过闭包改调用方手里的原始缓冲区 | [模型返回后](../internal/loop/event_test.go)的校验、采集与执行应使用同一份快照。[多项评测](../eval/eval_test.go)的每个检查和汇总应看到同一份原始证据。单线程串改也可能通过 `-race` |
| 取消与副作用 | 在启动前、模型交回完整答复时、工具执行中、两次工具调用之间分别取消 | 用[实际调用和事件](../internal/loop/event_test.go)、[下一轮历史](../session_interrupt_test.go)与 Trace 交叉核对。启动前事件不能证明实际调用。保留已确认结果，区分结果未知和未执行，追问不重放写入 |
| 会话串行化 | 用通道阻塞第一次调用，确认第二次已进入等待，再分别放行和取消。换成两个会话作对照 | [TestSessionConcurrency](../session_concurrency_test.go) 核对历史一次性追加、排队取消无事件、不同会话可并行。超时只用于防止测试挂起 |
| 流式预览 | 在首个片段后取消，或在工具参数已到齐但尚未收到 `[DONE]` 时断流 | [会话取消](../session_stream_test.go)核对历史不含半条回复。[流式工具测试](../providers/openai/stream_integration_test.go)核对断流时工具零执行，正常时按索引组装并整批校验 |
| 审批与恢复 | 同批连续暂停、在最后一步审批、让两个进程领取同一 ID | [审批测试](../checkpoint_test.go)核对决定只影响当前请求、预算不重置。[会话测试](../session_checkpoint_test.go)核对整轮只追加一次。[跨进程测试](../checkpoint_process_test.go)核对只有一个进程领取成功，两个工具各执行一次 |
| 正文采集 | 给输入、参数、结果、错误放入可识别的合成文本，再传入损坏的 JSON 参数 | [采集测试](../internal/loop/capture_test.go)检查默认序列化结果不泄露正文。开启采集后，坏参数不能让本轮回复和下轮输入一起丢失 |
| 重试与预算 | 先超时再成功，分别给出未知、显式零、部分已知和溢出的用量 | [重试测试](../internal/loop/attempt_test.go)核对 Step 与 Attempt。[预算测试](../eval/checks_test.go)区分已知小计超限和证据不足，汇总饱和时回到明细判定 |
| 外部证据 | 混入其他 Run 的步骤、错配父 ID、让同一目标 ID 指向两条记录，再与字段缺失的旧记录对照 | [归属冲突](../eval/evidence_test.go)在检查启动前拒绝。[缺失证据](../eval/checks_test.go)只影响依赖该证据的结论，[检查出错](../eval/eval_test.go)后仍执行其他项 |
| 离线追加评测 | 序列化后读回同一份 Trace，连续评测两次 | [TestVisibleRetry](../internal/loop/attempt_test.go)比较前后记录、模型与工具调用计数。只比较评测结论无法排除重放 |
| 新增归档或读取入口 | 从已有入口挑出能改变结论的反例，在新入口直接删改原始 JSON。分别传入缺失字段、`null` 和显式零值，再复用一个没有报告的 Run ID | 对照 [CSV 归档](../examples/coding/experiment_test.go)和[批量归档](../batch/archive_test.go)。完整用量必须有计数，显式零值有效。没有报告的运行仍参与归属和重复检查 |
| 调度与清理 | 分别在取得名额后、进入准备回调后取消，再让验收通过的样本清理失败 | 用[回调次数与样本状态](../batch/parallel_test.go)区分未启动和已取消。核对[清理错误与任务结论](../batch/lifecycle_test.go)能同时保留，归档恢复后结论不变 |
| 从单次扩展到重复或并发 | 保留单次结果作对照。故意复用可写目录验证残留能被检出，再用通道阻塞清理、倒序放行 | [隔离对照](../examples/coding/batch_test.go)能识别旧标记和隐藏测试。[并发测试](../batch/parallel_test.go)核对清理占用名额、轮间等待与计划顺序 |
| 跨组统计 | 先列出每项指标纳入哪些样本。构造单侧缺结果、各轮有效样本数不同、改善与回归相抵的用例 | [逐项核对](../batch/compare_test.go)计划数、覆盖数、共同分母和逐轮变化。从原始配对值复算均值，零分母时保留未知 |

### 端到端验收

新增或修改评测器、验收条件或质量门禁时，用已知正确和错误的产物验证判别能力。以[首版 CSV 场景](design.md#第一阶段验收标准)为例，先复现原始缺陷，再从同一快照分别应用正确修复和破坏兼容性的修复。两次 Run 都应正常结束并通过公开测试，独立兼容性检查应一过一败。核对失败的测试名和目标断言，排除环境故障或其他失败造成的误判。

再移除一份必要报告，确认依赖它的检查返回证据不足。换成格式损坏的报告，应得到[检查错误](evaluation.md#处理结果与错误)。运行 `go test -count=1 -v ./examples/coding` 验证 [CSV 示例](../examples/coding/README.md)，更多对照见[历史缺陷复验](../benchmarks/coding/README.md#离线复验)。

## 验证与提交

按要证明的结论选择验证方式。单元测试验证局部逻辑，预设模型验证执行流程，离线重评只验证已有证据下的判定。真实环境和真实模型测试显式启用，前者验证隔离和产物，后者用于衡量指定条件下的[策略效果](experiments.md#实验设计与结果解释)。

分次提交时，在首次提交前用 `git rev-parse HEAD` 记下任务基线。每个小任务按涉及的改动选择验证方式。

| 改动 | 验证方式 |
| --- | --- |
| 文档或技能 | 检查相对链接、锚点和示例。技能还要校验元数据，并用一个真实场景试用。仅改文档时无需初始化 Go 模块 |
| Go 行为 | 对改动的 Go 文件执行 `gofmt`，先跑相关测试，再在模块根目录运行 `go test ./...` 和 `go vet ./...` |
| 共享状态、会话或取消 | 增加能重现交错顺序的测试，并在支持的环境运行 `GOFLAGS=-race go test ./...` |
| Trace 或评测 | 以固定记录验证离线评测，覆盖缺失数据和兼容性。确认离线评测不修改输入、不重放模型或工具调用 |

验证通过后，用 `git diff --cached` 检查暂存区，确认只包含同一目的的改动。若验收后又补了测试或合入其他改动，按最终暂存内容核对格式和受影响的验证结果，随即提交。

交付前检查 `git diff --check` 和实际变更范围。分次提交时，将 `base` 设为之前记下的提交 ID，再用 `git diff --check "$base" HEAD` 和 `git diff --stat "$base" HEAD` 核对整次任务。简要说明验证结果和未覆盖项。

## 复盘与改进

修复缺陷时，先在旧实现上触发预期的断言失败，再用同一用例验证修复。若修复已提交，可用 `git archive` 将父版本导出到临时目录，只移入修复提交中的回归测试，对照修复版本运行。核对实际执行的测试名和失败原因。编译失败、环境错误和没有匹配到测试都不能证明复现成功。

例如验证评测快照时，在两个版本的模块根目录分别运行 `go test -count=1 -v -run '^TestStableEvaluationSnapshot$' ./eval`。第一个检查通过闭包改写原始数据，第二个检查应仍能读到修改前的 Token 数和报告内容。

遇到漏检或返工时，先找出哪个具体反例能暴露问题。能自动验证的优先补回归测试，需要判断的再补到现有指南或审查步骤。用原场景验证改进有效，已有规则足够时无需新增记录。
