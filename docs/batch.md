# 批量评测

[`batch.Run`](../batch/batch.go) 默认串行执行一轮。`Repeats: 3` 会把整套用例跑三轮，每个样本都重新准备环境。`Parallelism: 2` 允许同一轮最多两个样本同时工作。**一轮对应一份实验。** 运行两版 Agent 时，复用相同用例集，分别传入各版本的准备函数和独立的批次 ID。用 [`batch.Compare`](#跨轮统计比较) 比较完整批次，或取出单轮实验交给 [`eval.Compare`](experiments.md)。

批量执行会调用应用配置的模型和工具。只想更换检查规则时，可以直接对已保存的证据[离线评测](evaluation.md)。`batch` 仅依赖标准库、`eval` 和 `trace`，无需调整 Agent、Loop 或 Trace v1。

## 用例集与调用方式

先运行[示例](../batch/example_test.go)。`ExampleRun` 只读查询两项库存，茶的库存符合预期，咖啡的库存与预期不符。`ExampleRun_repeats` 每轮从 7 份库存开始，售出 1 份，三轮都应剩下 6 份。

```sh
go test -count=1 -run '^ExampleRun' -v ./batch
```

下面的片段放在返回 `([]eval.Experiment, error)` 的函数中。应用提供 CSV 任务、检查函数和 `prepare`，后者根据 `sample.Task.ID` 准备项目或只读查询。

```go
suite := batch.Suite{
	Revision: "coding-v1",
	Cases: []batch.Case{
		{
			Task:     eval.Case{ID: "csv", Input: csvTask},
			Checks:   csvChecks(),
			Required: []string{"TestCSV", "TestCompatibility"},
		},
		{
			Task:     eval.Case{ID: "query", Input: "csvfix"},
			Checks:   []eval.Check{eval.OutputEquals("ParseLine")},
			Required: []string{"output_equals"},
		},
	},
}
result, err := batch.Run(ctx, suite, batch.Options{
	ID: "base", Variant: "prompt-v1", Repeats: 3,
}, prepare)
if err != nil {
	// Inspect result.Samples here if the batch stopped early.
	return nil, err
}
rounds := make([]eval.Experiment, result.Repeats)
for i := range rounds {
	rounds[i], err = result.Experiment(i + 1)
	if err != nil {
		return nil, err
	}
}
return rounds, nil
```

- `Suite.Revision` 对应 `Experiment.SuiteRevision`。固定任务、初始数据、工具、预算和验收规则。改变固定条件时更新版本。原始输入只存在 `Task` 中，从 `Task.ID` 和 `Required` 生成 `eval.CaseSpec`。
- `Options.ID` 唯一标识一批，`Variant` 标识所测配置。`Repeats` 是总轮数，`Parallelism` 是并发上限，两者均不能为负，零值都按 1 处理。`Timeout` 覆盖单个样本从准备到评测的时间，零值沿用父上下文。`CleanupTimeout` 单独限制清理时间，零值取 10 秒。
- 调用外部代码前验证**整份计划**。批次 ID、配置版本、套件版本和用例集必须非空，用例 ID 唯一，每项检查有唯一名称及函数，必选集合非空、无重复且全部有对应检查。准备函数不能为空，时限不能为负。样本总数或结果切片字节数超出 `int` 范围时也会拒绝执行。错误包装 `eval.ErrInvalidInput`，不创建环境、不产生调用费用。
- 执行器在首轮前复制用例元数据、必选名和检查切片。所有轮次使用同一份计划，每次准备都收到独立快照。应用负责隔离闭包中的可变状态，并根据用例数、总轮数、步数和重试策略估算费用。

### 重复运行

上例在一个批次中安排六个样本。每轮都按声明顺序执行，上一轮最后一个环境清理完成后才开始下一轮。即使第一轮修复成功，第二轮仍要从原始缺陷开始。

| 轮次 | `Result.Samples` 中的位置 | 执行顺序 | 实验 ID |
| --- | --- | --- | --- |
| 1 | 0、1 | CSV 修复 → 只读查询 | `base/1` |
| 2 | 2、3 | CSV 修复 → 只读查询 | `base/2` |
| 3 | 4、5 | CSV 修复 → 只读查询 | `base/3` |

每个样本独立计时，普通失败不增加样本，后续轮次照常执行。只有能隔离副作用或允许重复执行的任务才适合多轮评测。删除目录无法撤销外部写入。

### 有限并发

给上例加上 `Parallelism: 2` 后，CSV 修复和只读查询可以并行。执行器按声明顺序分配样本，回调的实际开始和完成顺序可能变化。`Samples` 和每轮实验中的报告仍按计划顺序返回。并发度超过用例数时，只为本轮用例分配工作。单次 Run 内的工具调度保持原有行为。

每个名额从 `Prepare` 开始占用，直到 `Close` 返回才释放。慢清理会占用名额，所有环境都已清理后才进入下一轮。等待名额的时间只计入父上下文的期限。详见[并发示例](../batch/example_test.go)和[调度测试](../batch/parallel_test.go)。

启用并发前，应确保不同用例的准备函数、检查函数及其共享的计数器和外部资源可安全并发使用。父上下文取消会通知所有在途样本。环境回调 panic、清理失败或运行数据冲突会停止分配新样本，已启动样本按各自的上下文继续执行和清理。所有在途样本退出后才返回，多个错误可用 `errors.Is` 分别判断。

## 环境如何重置

每个样本由 `(批次 ID, 轮次, 用例 ID)` 唯一标识。轮次从 1 开始，调度前就确定。Run ID 在实际启动后产生，必须在整个批次内唯一，包括超时后只留下 Trace 的运行。一次 Run 中的模型重试只增加 Attempt。

```go
type Sample struct {
	BatchID string
	Variant string
	Round   int
	Task    eval.Case
}

type Environment struct {
	Run     func(context.Context) (trace.Run, error)
	Collect func(ctx context.Context, runID string) ([]eval.Evidence, error)
	Close   func(context.Context) error
}

type Prepare func(context.Context, Sample) (Environment, error)

func Run(ctx context.Context, suite Suite, opts Options, prepare Prepare) (Result, error)
```

| 阶段 | SDK 调用约定 | CSV 应用的职责 |
| --- | --- | --- |
| `Prepare` | 每个启动的样本调用一次，取得本次独占的可变环境 | 从同一份[初始项目](../examples/coding/project.go)创建临时副本，把工具绑定到该目录。需要 Docker 时先预检 |
| `Run` | 必需，至多调用一次。接收已结束运行的 Trace，连同可能的错误一起保留 | 调用 `agent.RunWith(ctx, sample.Task.Input, opts)`。若暂停，先由应用恢复，结束后返回 `result.Trace, err` |
| `Collect` | 可选，Run 无 Go 错误且上下文仍有效时调用一次。证据必须属于本次 Run | 此时才安装兼容性测试，执行独立验收，保留测试报告和必要产物 |
| `eval.Evaluate` | 从冻结的任务、Trace 和证据构造 `eval.Input`，调用用例声明的检查 | 用报告判定测试结果，区分测试失败、证据不足和检查器错误 |
| `Close` | 可选，准备函数交回的清理函数恰好调用一次。等它返回后才释放该名额 | 删除项目副本，回滚测试事务或释放租用的资源 |

**重置的验收标准是下一次运行看不见上一次的改动。** 可以为每个样本复制项目、恢复数据库快照或分配隔离的租户。只读查询可以复用不可变数据和并发安全的 Agent，省略 `Collect` 和 `Close`。会话、可写目录、工具状态和有游标的预设模型须按样本隔离。预热缓存只共享可信的只读内容。

例如只读查询可以把 [`Agent.RunWith`](../agent.go) 包成一次调用。下面的 `agent` 和 `opts` 由应用提供，示例不启用暂停。若用 `eval.OutputEquals` 检查答案，应用需要在 `opts.Capture` 中保留最终回答。

```go
prepare := func(_ context.Context, sample batch.Sample) (batch.Environment, error) {
	return batch.Environment{
		Run: func(ctx context.Context) (trace.Run, error) {
			r, err := agent.RunWith(ctx, sample.Task.Input, opts)
			return r.Trace, err
		},
	}, nil
}
```

### 暂停与批量执行

**启用检查点时，在 `Environment.Run` 内处理每次暂停。** 每次调用或[恢复](checkpoints.md#查看和恢复)后都要检查 `result.Pause`，直到运行结束再交回 Trace。等待时间计入样本超时，也会占用并发名额。需要跨进程等待人工审批时，可由应用单独管理运行和环境，结束后再[离线评测](evaluation.md#准备输入)。

若 Run 的 `Status` 为 `trace.Paused`，或 `StopReason` 为 `trace.AwaitingApproval` 或 `trace.StepPaused`，[批量执行器](../batch/sample.go)会拒绝这份快照，即使回调同时返回了错误。批次返回的错误和样本的 `StageRun` 错误都可用 `errors.Is(err, eval.ErrInvalidInput)` 判断。执行器不会代为审批、领取检查点或恢复运行。

- 该样本保留 Run ID、停止原因和 `Input.Trace`，跳过 `Collect` 和评测，`Report` 为空，`Outcome` 为 `unknown`。样本状态为 `error`，若同时取消或超时则保留相应状态。已提供的 `Close` 仍执行一次，应用应在清理前另存需要保留的资源。
- 停止分配新样本，已在途的样本继续执行和清理。已有结论保留在 `Samples` 中，整批无法导出实验、归档、汇总或参与比较。见[串行测试](../batch/lifecycle_test.go)和[并发测试](../batch/parallel_test.go)。

旧版可能已经为暂停样本生成报告。读取旧归档时，`Restore` 沿用已保存的报告，不会重新执行上述检查。比较前请核对 `Samples[].StopReason`，若发现暂停原因，应取得终态 Trace 重新评测。

### 隔离验收

[双用例验收](../examples/coding/README.md#批量评测与跨轮隔离)每轮从原始副本修复 CSV，再执行只读查询。共享目录的对照组会在后续轮次检测到上次写入的标记和隐藏测试。工具因沙箱故障需要中止运行时，可在 `Run` 中派生子上下文，只中止本次执行。独立测试放在 `Collect`，评测由 SDK 调用一次。

## 调度、错误和取消

普通错误记在 `SampleResult.Errors` 中，按 `Stage` 区分准备、执行、采集、评测和清理，可对 `Err` 使用 `errors.Is` 或 `errors.As`。单项检查出错记在 `Report.Errors` 中。顶层错误表示整批无效或提前停止。即使顶层错误为空，也应检查各样本的状态和结论。

| 发生的情况 | 已有事实和后续行为 |
| --- | --- |
| 准备失败 | 跳过 Run。若同时返回了 `Close`，仍执行清理。尚未交还的资源由准备函数自行释放。其他样本继续 |
| Run 出错或耗尽步数 | Go 错误与 Trace 分开保留。出错时跳过外部验收，若已有有效的终态 Trace 且上下文可用，仍做离线检查。未启动时返回 `trace.Run{}` 和错误，不生成报告。步数耗尽沿用[受控停止](execution.md#读取运行结果)，可正常收集证据。应用可把正常结束列为必选检查 |
| 验收失败或采集出错 | 测试断言失败应交回有效报告。采集过程出错则记录错误，保留已确认的证据，继续不依赖缺失证据的检查。`Report.Errors` 单独展示 |
| 单个样本超时 | 停止启动该样本的后续工作，等待已启动调用协作退出，保留部分 Trace 或报告。超时本身不阻止后续调度，清理失败仍会停止调度 |
| 父上下文取消 | 停止分配，在每个阶段调用前再次检查。未开始的样本保留计划，标记 `not_started`。等待已启动的工作退出和清理，返回部分结果及可用 `errors.Is` 判断的上下文错误 |
| 清理失败 | 停止准备新样本，返回部分结果及清理错误。已有的任务判定和报告仍然有效 |
| 契约错误 | 准备成功却未提供 `Run`、执行成功却没有有效 Trace、[返回暂停快照](#暂停与批量执行)、重复 Run ID 或证据归属冲突都属于无效输入。停止分配，保留排查信息，拒绝把有冲突的批次导出为有效实验 |

清理用 `context.WithoutCancel` 保留上下文值并另设有限的清理期限。超时信号要求回调协作退出，SDK 会等回调返回再清理。环境回调发生同步 panic 时记录阶段和 `batch.ErrCallbackPanic`，省略 panic 内容，停止新调度，执行已交回且尚未调用的清理函数。清理本身失败或 panic 不重试。检查函数的 panic 继续由 `eval.Evaluate` 隔离。

## 结果与比较

### 保留完整计划

`Result` 保存批次 ID、配置版本、固定条件版本、实际采用的总轮数、用例清单和 `Samples`。`Cases` 只列一次用例，`Samples` 按轮次和用例顺序保留每个计划位置，即使还没启动。每条记录保留轮次、用例 ID、执行状态、可用的 Run ID 和停止原因、可选的 `eval.Report` 及各阶段错误。

`Status` 区分 `not_started`、`completed`、`error`、`timeout` 和 `canceled`。`Outcome` 沿用已有[必选检查规则](experiments.md#应用指定验收条件)，缺报告为 `unknown`。正常跑完且测试失败的样本是 `completed` 和 `fail`。验收通过后清理失败是 `error` 和 `pass`。若取消后清理也失败，保留取消和清理两项事实。

`SampleResult.Input` 在内存中保留 `eval.Input` 快照，便于排查和重评。执行器在 `Run` 返回时复制 Trace，在 `Collect` 返回时复制证据。若运行未启动，`Run` 返回零值 Trace 和错误，`Input` 为 `nil`。引用临时文件的产物须在清理前转存。大批次需考虑内存开销。

### 生成实验

[`result.Experiment(round)`](../batch/result.go) 返回第 `round` 轮独立的 `eval.Experiment` 快照，ID 为 `批次ID/轮次`。每份实验都包含完整用例计划，只装入该轮实际取得的报告，包括检查中断时的部分报告。修改公开的样本或先前导出的报告不会改变下次导出的检查结论。

例如上面的串行批次在第二轮 CSV 验收完成后清理失败，第一轮仍有两份报告，第二轮有一份，第三轮只保留计划。取消时同样可以导出未启动轮次的计划。越界轮次和无效计划返回包装了 `eval.ErrInvalidInput` 的错误。若出现跨轮 Run ID 重复或证据归属冲突，整批拒绝导出，各样本已有的判定仍保留在 `Samples` 中。见[重复运行测试](../batch/repeats_test.go)。

用 `experiment.Outcomes()` 查看本轮每个用例的结论，用 `eval.Compare(base, candidate)` 比较两版的单轮实验。需要重新评测时另存 `Input`。

### 多轮归档

直接序列化 `Result` 只保存包含计划、标识、状态、结论和出错阶段的索引，读回索引无法恢复实验。要跨进程比较整批结果，请显式调用 [`result.Archive()`](../batch/archive.go)，用应用自己的存储保存。归档保留每个计划位置、运行 ID、停止原因、错误阶段和已有报告。报告可能包含敏感的检查理由。归档省略 Trace、原始输入、外部证据和错误原文。

以下片段放在返回 `(batch.Result, error)` 的函数中，演示 JSON 往返。

```go
archive, err := result.Archive()
if err != nil {
	return batch.Result{}, err
}
data, err := json.Marshal(archive)
if err != nil {
	return batch.Result{}, err
}
var saved batch.Archive
if err := json.Unmarshal(data, &saved); err != nil {
	return batch.Result{}, err
}
return saved.Restore()
```

`Restore` 按轮次和用例 ID 恢复顺序，校验计划、状态、报告归属和批内 Run ID 唯一性，按必选检查重新汇总已有报告。即使某个样本没有报告，也必须保留计划位置和已产生的 Run ID。缺项、重复、越界或归属冲突会返回包装了 `eval.ErrInvalidInput` 的错误。JSON 中标记为完整的 Token 用量必须有对应数字，显式的 0 有效，缺失或 `null` 会在解码时被拒绝。恢复过程不会调用检查、模型或工具。见[归档测试](../batch/archive_test.go)。

## 跨轮统计比较

[`result.Summary()`](../batch/compare.go) 返回单版汇总，`Cases` 按用例 ID 升序排列，`Totals` 覆盖所有计划样本。每项的 `Covered` 为通过次数加失败次数，`PassRate` 为通过次数除以 `Covered`。分母为零时返回 `nil`，序列化为 `null`。未知样本仍计入 `Planned`。例如三次计划中两次通过、一次准备失败，应显示“通过 2/2，覆盖 2/3，准备失败 1 次”。`PrepareFailed` 是出错阶段含 `prepare` 的样本数，已包含在未知次数内。

`batch.Compare(base, candidate)` 接收 `batch.Run` 或 `Archive.Restore` 返回的两个 `Result`。它使用冻结的快照，修改公开的样本和导出的报告不会改变下一次比较。批次 ID 必须不同，轮数、固定条件版本、用例和每例必选检查集合必须一致。两批所有 Run ID 都不能复用，包括跨轮和没有评测报告的运行。输入冲突时返回空比较结果和包装了 `eval.ErrInvalidInput` 的错误。

运行[完整示例](../batch/example_test.go)查看两个版本的库存查询。六个计划位置中有五个共同可判定，基线通过率为 60%，候选通过率为 100%，差值为 0.4，即提升 40 个百分点。

```sh
go test -count=1 -run '^ExampleCompare$' -v ./batch
```

| 比较结果字段 | 如何解读 |
| --- | --- |
| `Baseline`、`Candidate` | 各版独立的计数、覆盖数和观测通过率，与 `Summary` 一致 |
| `Totals` | 按计划位置统计改善、回归、双方通过、双方失败和无法判断的次数 |
| `Rates` | 只纳入双方都可判定的样本，`Pairs` 是共同分母。`Delta` 为候选减基线，范围为 −1 到 1。没有配对时三项比率均为 `nil` |
| `Metrics` | 仅在双方都通过的样本中，分别计算输入 Token、输出 Token 和 Run 耗时的配对均值与差值 |
| `Cases` | 每个用例的上述统计，按用例 ID 升序排列 |
| `Rounds` | 每轮的 [`eval.Compare`](experiments.md#比较报告) 明细。`Rounds[0]` 对应第一轮，可查看每项检查变化和报告的 Run ID |
| `UnreportedRuns` | 已启动但没有报告的运行，保留批次 ID、轮次、用例 ID 和 Run ID |

以下两例来自[统计回归测试](../batch/compare_test.go)。

| 用例 | 基线三轮 | 候选三轮 | 共同可判定 | 观察 |
| --- | --- | --- | --- | --- |
| CSV | 通过、通过、失败 | 通过、失败、通过 | 3/3 | 两侧均为 2/3。第 2 轮回归，第 3 轮改善 |
| JSON | 失败、通过、通过 | 通过、未知、通过 | 2/3 | 配对后从 1/2 到 2/2，另有一轮无法判断 |

全批两版独立通过率为 4/6 和 4/5，配对通过率为 3/5 和 4/5。差值为 0.2。各轮和各用例的覆盖数可能不同，整批通过率直接用样本计数计算。效率沿用[配对统计](experiments.md#比较报告)，从原始样本逐指标精确累计，再除以各指标的配对数。耗时仅使用 Trace 中的 Run 时长，单位为纳秒，环境准备、验收、清理和整批墙钟耗时均不计入。轮次只用来匹配计划位置，观测差值不能证明改善具有统计显著性。
