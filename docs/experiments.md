# 实验数据与离线版本比较

把实验清单和已有评测报告交给 `eval.Compare`，可以找出哪些任务改善了、哪些退步了、哪些暂时无法判断，并通过 Run ID 查到两边的证据。比较过程完全离线。可以直接[运行 CSV 示例](../examples/coding/README.md#离线比较两份实验)查看 JSON 报告。

## 先看一次比较

把 [Coding Agent 示例](../examples/coding/README.md)的 `compatible` 作为基线，`regression` 作为候选。应用读回两个 JSON 文件，取出各自的 `Report`，分别记为 `before` 和 `after`。下面的代码放在返回 `error` 的函数中，完整示例见 [ExampleCompare](../eval/compare_example_test.go)。

```go
cases := []eval.CaseSpec{
	{ID: "csv", Required: []string{"TestCSV", "TestCompatibility"}},
}
base := eval.Experiment{
	ID: "batch-01", Variant: "compatible", SuiteRevision: "csv-v1",
	Cases: cases, Reports: []eval.Report{before},
}
candidate := eval.Experiment{
	ID: "batch-02", Variant: "regression", SuiteRevision: "csv-v1",
	Cases: cases, Reports: []eval.Report{after},
}
diff, err := eval.Compare(base, candidate)
if err != nil {
	return err
}
for _, c := range diff.Cases {
	fmt.Println(c.CaseID, c.Change, c.Baseline.RunID, c.Candidate.RunID)
}
return nil
```

预期只有一行 `csv regressed <基线 RunID> <候选 RunID>`。展开这行可以看到原因。

| 检查 | 用途 | 基线 | 候选 |
| --- | --- | --- | --- |
| TestCSV | 必须通过 | pass | pass |
| TestCompatibility | 必须通过 | pass | fail |
| first_model_call | 诊断 | pass | pass |
| instruction | 诊断 | insufficient_evidence | insufficient_evidence |

两次运行都正常结束，各有 4 步、5 次请求尝试和 4 次工具调用。预设模型未报告 Token，无法比较用量。示例命令预先知道候选会失败，因此能以成功退出码确认检出了回归。比较器只读取两边的检查结果，候选任务仍然失败。

## 一份实验记录什么

一次实验代表某个 Agent 配置在一套固定条件下的一批运行。基线与候选由调用参数的顺序决定，同一份实验可以在下一次比较中充当基线。

```go
type Experiment struct {
	ID            string
	Variant       string
	SuiteRevision string
	Cases         []CaseSpec
	Reports       []Report
}

type CaseSpec struct {
	ID       string
	Required []string
}

func Compare(baseline, candidate Experiment) (Comparison, error)
```

| 字段 | 由谁填写，解决什么问题 |
| --- | --- |
| `ID` | 应用为每批实验分配独立标识。同一配置重跑会得到新的实验 ID |
| `Variant` | 应用提供可追溯的配置版本，例如模型、提示词、上下文策略的版本组合。允许两个独立批次使用同一配置 |
| `SuiteRevision` | 应用标识本次固定的条件，包括用例输入、初始快照、工具、预算、验收测试和检查实现的版本。改变固定条件就要换版本 |
| `Cases` | 运行前确定的用例清单。每项有稳定 ID 和至少一个必须通过的检查名。即使两边都漏跑了某个用例，清单也能让它出现在报告里 |
| `Reports` | 已取得的 [`eval.Report`](../eval/eval.go) 列表，可以为空。用 `CaseID` 对应计划，用 `RunID` 回查 Trace。首版每个用例每侧最多一份报告 |

`Trace.AgentID` 标识[启动运行的 Agent 实例](../agent.go)，[跨进程恢复](checkpoints.md#事件与-trace)时仍保留原值，无法承担配置版本的职责。

## 实验设计与结果解释

- **明确变量**。比较提示词时，只改变 `Variant` 中的提示词版本，保持模型、工具、预算和验收条件一致。SDK 核对版本声明，应用负责核实实际环境。
- **保留基线**。选用已核验的运行归档，日常验证只读。固定条件改变时更新 `SuiteRevision` 并另建基线，保留旧归档。检查同名但判定条件改变也要换版本。
- **同时报告质量和消耗**。列出计划数、可判定数、未知数及逐例回归。整批用量计入失败和中断的已知消耗，缺失部分标为未知。[配对效率](#比较报告)另列各指标的有效配对数。少跑任务、提前退出或放宽验收导致的用量下降不能证明效率提升。
- **限定结论范围**。单次观测不支持稳定性或因果结论。评估稳定性时，按[跨轮统计比较](batch.md#跨轮统计比较)检查逐轮变化和覆盖情况。

### 与现有归档衔接

[示例应用](../examples/coding/experiment.go)在运行前保存实验 ID、配置版本、固定条件版本和用例清单，保存 `<RunID>.json` 后补上对应关系。下面是一份应用层索引示意。SDK 接收内存数据，文件布局由应用决定。

```json
{
  "ID": "batch-01",
  "Variant": "compatible",
  "SuiteRevision": "csv-v1",
  "Cases": [{"ID": "csv", "Required": ["TestCSV", "TestCompatibility"]}],
  "Runs": [{"CaseID": "csv", "RunID": "run-a"}]
}
```

应用按 `Runs` 加载归档，把有效的报告装入 `Experiment.Reports`。加载时核对索引、`Input.Case.ID`、`Input.Trace.ID` 及报告中的两个 ID。重复映射、归属冲突、文件读取失败或格式损坏都属于加载错误。索引只用非敏感标识，模型参数、指令正文和凭证无需写入。

读 JSON 时，应用还需检查标为完整的 Token 数是否真的存在。Go 把缺少的数值字段解码为零，传给 `eval.Compare` 后就无法区分缺失和已知零。示例拒绝完整标识为真但对应数字缺失或为 `null` 的记录。

[执行中断](../examples/coding/acceptance.go)时可能已有 Trace，归档中的 `Report` 却仍是零值。应用保留索引中的 Run ID，核对两侧没有复用同一次运行，再跳过空报告。比较结果会标明缺报告，应用仍可按实验 ID 和用例 ID 查到这次中断。部分填充却缺少标识的报告应当报错。

旧归档只有 [`Input`、`Report` 和 `Source`](../examples/coding/acceptance.go)。可依据原命令输出或实验记录补充映射，无法确认版本时不按文件顺序或测试成败猜测。

比较时信任已保存的报告，不从 Trace 重新计算指标。用现有 CSV 归档试验时，一份报告保存的耗时为 1.081636 秒，按 JSON 中的时间戳重算得到 1.081668 秒。时间戳序列化会丢失 Go 单调时钟读数，不能要求重算耗时逐纳秒相等。

需要换检查规则时，先用两边的原始证据[离线重新评测](evaluation.md)，再按统一的新规则比较。证据不足时保留未知。要验证新模型或提示词的效果，仍需重新运行任务。

## 怎样判定变化

### 先校验，再配对

1. 两边实验 ID 必须不同，`SuiteRevision`、计划中的用例 ID 集合及每个用例的必选检查集合必须相同。**计划冲突时拒绝比较，报告缺失时保留该行。**
2. 标识和名称不能为空或全空白，按原字符串精确匹配。计划不能为空，用例 ID 和同一用例内的必选名不能重复。报告必须有已列入计划的 `CaseID` 和非空 `RunID`。同侧重复用例或两批中重复使用同一 Run 均拒绝，防止静默覆盖或拿同一次执行充当两次样本。
3. 每份报告的 `Results` 和 `Errors` 合起来按检查名唯一。结论沿用 [`Verdict` 的校验](../eval/eval.go)。`Errors` 中有检查名就算检查出错，JSON 往返后原始 `Err` 会被省略。非法输入返回包装了 `eval.ErrInvalidInput` 的错误和空比较结果。
4. 按 `CaseID` 配对，按检查名对齐必选项及两侧实际出现的检查。用例和检查均按名称升序输出，打乱输入顺序不改变结果。比较器不修改输入，结果不共享输入的可变切片。

### 应用指定验收条件

首版支持一种显式规则，应用列出的检查必须全部通过。诊断项单独展示。需要更复杂的条件时，应用可写一项 [`eval.Check`](evaluation.md#编写检查) 表达组合规则，并只把该项列为必选。比如还要求正常结束，可以在检查中读取 `Trace.StopReason`。

| 单侧的必选检查 | 任务结论 |
| --- | --- |
| 至少一项明确失败 | `fail`。即使另一项缺证或出错，已知失败仍然成立，其他问题照常列出 |
| 全部明确通过 | `pass` |
| 其余情况，包括整份报告缺失 | `unknown`，保留具体原因 |

单项保留原来的 `pass`、`fail`、`insufficient_evidence`。比较报告另行标识 `check_error`、`missing_check` 和 `missing_report`，不扩展 `eval.Status`。例如评测中途取消，已得到的结论仍有效，未返回的必选项标为缺失。仅凭部分报告无法推断取消原因。

| 基线 | 候选 | `Change` |
| --- | --- | --- |
| fail | pass | `improved` |
| pass | fail | `regressed` |
| pass | pass | `both_passed` |
| fail | fail | `both_failed` |
| unknown | 任意 | `inconclusive` |
| pass 或 fail | unknown | `inconclusive` |

两边都失败时仍要展示各项变化。例如候选修复了转义问题，却破坏了兼容性。只看任务总数或最终结论会漏掉这两个变化。

## 比较报告

[`Comparison`](../eval/compare.go) 保存两侧实验 ID、配置版本、共同的固定条件版本、逐例结果和[汇总](../eval/metrics.go)。只带标识、状态和数值，不复制检查理由、错误原文或任务正文。应用负责渲染和决定是否阻止发布。

| 输出 | 含义 |
| --- | --- |
| `Cases` | 每行有 `CaseID`、`Change`、`Baseline`、`Candidate` 和按名对齐的 `Checks`。每侧保留 Run ID、任务结论和原始 `Summary`，无报告时 Run ID 为空、汇总缺失。每项注明是否必选及两侧状态 |
| `Totals` | 计划总数、上述五类各自的数量。五类之和必须等于计划总数。可判定对数为总数减去 `inconclusive` 数 |
| `Metrics` | 输入 Token、输出 Token 和 Run 耗时分别给出有效配对数、基线均值、候选均值和差值。差值统一按候选减基线计算 |

通过数在同一批可判定用例上统计。`Totals.BaselinePassed()` 和 `Totals.CandidatePassed()` 分别计算 `both_passed + regressed` 和 `both_passed + improved`。例如计划 10 个任务、2 个无法判断时，展示“基线 6/8，候选 7/8，另有 2 个无法判断”。`Totals.Comparable()` 为零时，显示“无可判定用例”。

效率汇总先回答“同样完成任务，哪版消耗更少”。只选两边都通过的用例，每个指标再独立筛选两侧都有可靠数据的配对。失败、漏跑或提前停止导致的低消耗容易使均值失真，逐例仍可查看所有已记录的消耗。

- 输入和输出分别要求两侧 [`Usage`](../trace/summary.go) 的对应完整标识为真。明确的零可参与均值，已知小计只作展示。
- 耗时取 `Summary.Duration`，包含运行期间等待审批或交接的时间，不含环境准备和独立验收。两侧都大于零才纳入。现有汇总无法区分零耗时和时间戳缺失，首版保守舍弃零值。
- `Metrics.InputTokens`、`OutputTokens`、`Duration` 分别提供 `Pairs`、`BaselineMean`、`CandidateMean` 和 `Delta`。耗时单位为纳秒。`Pairs` 为零时，后三项均为 nil。计数或耗时为负的报告视为无效输入。
- 每个指标先精确累计，用总量之差除以配对数得到差值，最后才转为 `float64`。即使很大的两个均值舍入后相同，差值仍可能非零。步骤、尝试和工具计数只显示逐例可见值。

## 验收与范围

比较逻辑位于 `eval`，只读内存中的报告，无文件操作、回调或模型与工具调用。只看一版时，`experiment.Outcomes()` 用同样的校验和必选检查规则，按用例 ID 返回结论。缺报告的计划项保留为 `unknown`。

应用也可以用 [`batch.Run`](batch.md) 运行一套用例，调用 `result.Experiment(round)` 取出指定轮次的实验。轮次从 1 开始。每份实验内每个用例最多一份报告，重复运行产生新的 Run ID，模型请求的 Attempt 仍只表示单次运行内的请求尝试。比较多轮结果时，[`batch.Compare`](batch.md#跨轮统计比较) 逐轮调用 `eval.Compare`，再用 [`eval.Summarize`](../eval/metrics.go) 汇总原始配对数据。

| 验证 | 覆盖场景 |
| --- | --- |
| [配对与判定](../eval/compare_test.go) | 两例一升一降时，双方总通过数相同，仍能定位四份报告。另测计划冲突、重复标识、缺报告、检查出错和 JSON 往返 |
| [汇总与效率](../eval/metrics_test.go) | 一对输入 Token 从 100 降到 80，加入单侧缺用量的记录和更快的失败记录后，差值仍为 −20。另测已知零、时间戳缺失、全部不可判定及大数累加 |
| [归档比较](../examples/coding/progress_test.go) | 移除临时项目后，从原始记录连续比较两次，结果一致。反向比较检出改善。另测中断与[归档归属冲突](../examples/coding/experiment_test.go) |
