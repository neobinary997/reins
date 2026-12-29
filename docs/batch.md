# 批量评测

[`batch.Run`](../batch/batch.go) 按声明顺序串行执行一套用例，逐例调用应用提供的环境准备和清理函数。**当前支持一轮，每个用例至多执行一次。** 运行两版 Agent 时，复用相同用例集，分别传入各版本的准备函数和独立的批次 ID。两份实验可以直接交给 [`eval.Compare`](experiments.md)。

批量执行会调用应用配置的模型和工具。只想更换检查规则时，可以直接对已保存的证据[离线评测](evaluation.md)。`batch` 仅依赖标准库、`eval` 和 `trace`，无需调整 Agent、Loop 或 Trace v1。

## 用例集与调用方式

先运行[只读查询示例](../batch/example_test.go)。两项查询都正常结束。茶的库存符合预期，咖啡的库存与预期不符。

```sh
go test -count=1 -run '^ExampleRun$' -v ./batch
```

下面的片段放在返回 `(eval.Experiment, error)` 的函数中。应用提供 CSV 任务、检查函数和 `prepare`，后者根据 `sample.Task.ID` 准备项目或只读查询。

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
	ID: "base", Variant: "prompt-v1",
}, prepare)
if err != nil {
	// Inspect result.Samples here if the batch stopped early.
	return eval.Experiment{}, err
}
return result.Experiment(1)
```

- `Suite.Revision` 对应 `Experiment.SuiteRevision`。固定任务、初始数据、工具、预算和验收规则。改变固定条件时更新版本。原始输入只存在 `Task` 中，从 `Task.ID` 和 `Required` 生成 `eval.CaseSpec`。
- `Options.ID` 唯一标识一批，`Variant` 标识所测配置。`Repeats` 和 `Parallelism` 当前只接受 0 或 1，均表示一轮串行执行。`Timeout` 覆盖单个样本从准备到评测的时间，零值沿用父上下文。`CleanupTimeout` 单独限制清理时间，零值取 10 秒。
- 调用外部代码前验证**整份计划**。批次 ID、配置版本、套件版本和用例集必须非空，用例 ID 唯一，每项检查有唯一名称及函数，必选集合非空、无重复且全部有对应检查。准备函数不能为空，时限不能为负。错误包装 `eval.ErrInvalidInput`，不创建环境、不产生调用费用。
- 执行器复制用例元数据、必选名和检查切片。每次准备都收到独立快照。应用负责隔离闭包中的可变状态，并根据用例数、步数和重试策略估算费用。

## 环境如何重置

每个样本由 `(批次 ID, 轮次, 用例 ID)` 唯一标识。轮次从 1 开始，调度前就确定。Run ID 在实际启动后产生。一次 Run 中的模型重试只增加 Attempt。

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
| `Run` | 必需，至多调用一次。接收一份 Trace，连同可能的错误一起保留 | 调用 `agent.RunWith(ctx, sample.Task.Input, opts)`，返回 `result.Trace, err`。沿用应用的取消和工具策略 |
| `Collect` | 可选，Run 无 Go 错误且上下文仍有效时调用一次。证据必须属于本次 Run | 此时才安装兼容性测试，执行独立验收，保留测试报告和必要产物 |
| `eval.Evaluate` | 从冻结的任务、Trace 和证据构造 `eval.Input`，调用用例声明的检查 | 用报告判定测试结果，区分测试失败、证据不足和检查器错误 |
| `Close` | 可选，准备函数交回的清理函数恰好调用一次。等它返回后才准备下一个环境 | 删除项目副本，回滚测试事务或释放租用的资源 |

**重置的验收标准是下一次运行看不见上一次的改动。** 可以为每个样本复制项目、恢复数据库快照或分配隔离的租户。只读查询可以复用不可变数据和并发安全的 Agent，省略 `Collect` 和 `Close`。会话、可写目录、工具状态和有游标的预设模型须按样本隔离。预热缓存只共享可信的只读内容。

例如只读查询可以把 [`Agent.RunWith`](../agent.go) 包成一次调用。下面的 `agent` 和 `opts` 由应用提供。若用 `eval.OutputEquals` 检查答案，应用需要在 `opts.Capture` 中保留最终回答。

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

完整的[双用例验收](../examples/coding/README.md#单轮批量评测)把 CSV 修复和只读查询放在同一套用例里。工具因沙箱故障需要中止运行时，可在 `Run` 中派生子上下文，只中止本次执行。独立测试放在 `Collect`，评测由 SDK 调用一次。

## 调度、错误和取消

普通错误记在 `SampleResult.Errors` 中，按 `Stage` 区分准备、执行、采集、评测和清理，可对 `Err` 使用 `errors.Is` 或 `errors.As`。单项检查出错记在 `Report.Errors` 中。顶层错误表示整批无效或提前停止。即使顶层错误为空，也应检查各样本的状态和结论。

| 发生的情况 | 已有事实和后续行为 |
| --- | --- |
| 准备失败 | 跳过 Run。若同时返回了 `Close`，仍执行清理。尚未交还的资源由准备函数自行释放。其他样本继续 |
| Run 出错或耗尽步数 | Go 错误与 Trace 分开保留。出错时跳过外部验收，若已有有效 Trace 且上下文可用，仍做离线检查。未启动时返回 `trace.Run{}` 和错误，不生成报告。步数耗尽沿用[受控停止](execution.md#读取运行结果)，可正常收集证据。应用可把正常结束列为必选检查 |
| 验收失败或采集出错 | 测试断言失败应交回有效报告。采集过程出错则记录错误，保留已确认的证据，继续不依赖缺失证据的检查。`Report.Errors` 单独展示 |
| 单个样本超时 | 停止启动该样本的后续工作，等待已启动调用协作退出，保留部分 Trace 或报告，清理后继续下一项 |
| 父上下文取消 | 停止分配，在每个阶段调用前再次检查。未开始的样本保留计划，标记 `not_started`。等待已启动的工作退出和清理，返回部分结果及可用 `errors.Is` 判断的上下文错误 |
| 清理失败 | 停止准备新样本，返回部分结果及清理错误。已有的任务判定和报告仍然有效 |
| 契约错误 | 准备成功却未提供 `Run`、执行成功却没有有效 Trace、重复 Run ID 或证据归属冲突都属于无效输入。停止分配，保留排查信息，拒绝把有冲突的批次导出为有效实验 |

清理用 `context.WithoutCancel` 保留上下文值并另设有限的清理期限。超时信号要求回调协作退出，SDK 会等回调返回再清理。环境回调发生同步 panic 时记录阶段和 `batch.ErrCallbackPanic`，省略 panic 内容，停止新调度，执行已交回且尚未调用的清理函数。清理本身失败或 panic 不重试。检查函数的 panic 继续由 `eval.Evaluate` 隔离。

已经开始的样本不自动补跑。删除工作目录无法撤回外部写入，应用应隔离有副作用的操作。

## 结果与比较

### 保留完整计划

`Result` 保存批次 ID、配置版本、固定条件版本、重复次数、用例清单和 `Samples`。每个计划位置都有一条记录，即使还没启动。每条记录保留轮次、用例 ID、执行状态、可用的 Run ID 和停止原因、可选的 `eval.Report` 及各阶段错误。

`Status` 区分 `not_started`、`completed`、`error`、`timeout` 和 `canceled`。`Outcome` 沿用已有[必选检查规则](experiments.md#应用指定验收条件)，缺报告为 `unknown`。正常跑完且测试失败的样本是 `completed` 和 `fail`。验收通过后清理失败是 `error` 和 `pass`。若取消后清理也失败，保留取消和清理两项事实。

执行器在内存中保留每个已启动 Run 的 `eval.Input` 快照，便于排查和重评。Run 返回时立即复制 Trace，采集返回时立即复制证据。引用临时文件的产物须在清理前转存。大批次需考虑内存开销。

### 生成实验

[`result.Experiment(1)`](../batch/result.go) 返回独立的 `eval.Experiment` 快照，ID 为 `批次ID/1`。计划始终完整，只装入实际取得的报告，包括检查中断时的部分报告。修改公开的样本或先前导出的报告不会改变下次导出的检查结论。取消或清理失败时仍可取出有效实验。轮次越界、计划无效或运行数据冲突时返回包装了 `eval.ErrInvalidInput` 的错误。

用 `experiment.Outcomes()` 查看本版每个用例的结论，用 `eval.Compare(base, candidate)` 比较两版。序列化 `Result` 只会得到包含计划、标识、状态、结论和出错阶段的索引，读回索引无法恢复实验。需要离线比较时另存实验，需要重新评测时另存 `Input`。应用负责保护原始证据和检查理由。

## 后续设计（尚未实现）

**一轮对应一份实验。** 计划让两例各运行三轮，得到六个独立样本和三份实验。每轮恢复相同的起始快照。调度前检查样本总数是否溢出。有限并发的上限覆盖准备到清理，整轮清理完成后才开始下一轮。结果按轮次和声明顺序返回。多轮归档需核对各轮每例到 Run ID 的映射，包含有 Trace 却无报告的样本。

先按用例报告通过、失败、未知和计划次数。单个版本的观测通过率为 `通过 / (通过 + 失败)`，分母为零时留空。始终同时显示覆盖数。例如三次计划中两次通过、一次准备失败，应显示“通过 2/2，覆盖 2/3，准备失败 1 次”。

拟议的 `batch.Compare(base, candidate)` 先核对批次独立、重复次数相同、用例和固定条件一致，所有 Run ID 互不重叠。按相同轮次调用 `eval.Compare`，再按用例汇总双方都可判定的轮次。各轮的检查变化和 Run ID 仍可展开。下面是示意数据。

| 用例 | 基线三轮 | 候选三轮 | 共同可判定 | 观察 |
| --- | --- | --- | --- | --- |
| CSV | 通过、通过、失败 | 通过、失败、通过 | 3/3 | 两侧均为 2/3。第 2 轮回归，第 3 轮改善 |
| JSON | 失败、通过、通过 | 通过、未知、通过 | 2/3 | 配对后从 1/2 到 2/2，另有一轮无法判断 |

轮次标识匹配计划位置，不保证两次模型采样随机性相同。首版显示观测差值、覆盖数和明细，不给整例自动下“稳定改善”的结论。效率沿用[配对统计](experiments.md#比较报告)，用双方都通过的原始样本逐指标累计，不能直接平均各轮均值。Run 耗时与准备、验收、清理及整批墙钟耗时分开。

### 后续验收

草案阶段用临时串行程序试跑了上表的合成结果，调用现有的 `Agent.Run`、`eval.Evaluate` 和 `eval.Compare`。两版共 12 个计划样本，其中一次在创建目录后模拟准备失败，得到 11 个独立 Run 和 12 次清理。每次验收在目录中写入标记文件，独立目录下没有样本读到旧标记。对照组故意让 6 个样本共用目录并保留标记，后 5 次都读到了旧文件。另用只读查询验证可省略采集和清理。试验只验证数据衔接和隔离方法，以下仍需正式实现与测试。

1. **加入重复与隔离。** 两例各三轮，得到六个独立样本。第一轮写入标记并安装隐藏测试，后续轮次都看不到。故意共享目录作反例。模拟准备失败、执行中断和检查出错，核对清理次数、缺失位置和每轮报告归属。
2. **加入有限并发和跨轮汇总。** 用通道控制启动、取消、清理和乱序完成。并发峰值不超限，取消后不再准备新环境，所有已交回的清理函数恰好执行一次。用上表验证配对分母和覆盖率。移除环境后从归档重复比较，确认没有新增模型或工具调用。
