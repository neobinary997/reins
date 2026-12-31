# 重复操作检测

[`repeat.Policy`](../repeat/detect.go) 只比较本次运行已经完成的工具结果。零值不检测。先用 [`Detect` 示例](../repeat/detect_test.go)观察，再根据任务决定是否提示。检测器不执行工具，也不把比较键写入 Trace。

## 如何判断重复

传入本次 Run 从初始用户输入开始的完整消息，排除以往轮次和请求裁剪。每个成功的工具结果交给 `Classify`，返回三个比较键。

| 键 | 应用提供的内容 |
| --- | --- |
| `Operation` | 可比较的操作与范围，例如文件和实际返回的起止行。空串排除该操作并重置计数，可用于轮询或写入。 |
| `Outcome` | 结果中有意义的内容。去除时间戳等噪声前，先确认这些差异不会影响判断。 |
| `Progress` | 应用确认的进展标记，例如数据版本。只有能确认期间没有相关变化时才复用标记。缺失标记时只能得到 `Confirmed == false` 的疑似重复。 |

同一操作、结果和进展标记连续出现 `Consecutive` 次，或两个不同操作按相同顺序交替出现 `Cycles` 轮，可产生一次信号。阈值低于 2 时分别采用 3 和 2。交替查询中每个操作的结果都必须对应相同。新结果、进展变化、用户插话、失败、拒绝及中断会打断原有判断。准备重试时，应用也可主动排除一次结果。

`Detect` 只报告最后一批中新达到且在批末仍然成立的重复。并行工具按模型请求顺序比较。若同批后面的工具改变了状态，先前的建议失效。对同一份输入重复调用会得到相同结果。记录时按 Run 和步骤去重，勿把每次重算当成新工具执行。

## 如何保存进展

检测器从原始消息重建计数。分类函数应无副作用，按 Run、`Result.Step` 和 `Result.Call.ID` 查询当时的进展记录。调用 ID 在另一步可以复用。应用需保留各次操作完成时的版本，只用当前工作区版本回填会掩盖中途变更。跨进程恢复时一并恢复这些记录。证据不足时返回空的进展标记，无法安全比较时返回空的 `Fact`。

[编程任务对照](../benchmarks/coding/repeat_test.go)分别关闭和打开观察，核对每次模型请求、实际工具次数、诊断和最终文件。整包测试是否已通过由应用独立判断。重复单测不会升级为整包通过，新编辑或测试失败会撤销当前验证状态。

## 选择是否提示

以下示例假设本轮只读同一份不可变目录，`lookup` 使用固定格式的参数。可变数据应读取工具完成时保存的进展标记，区分版本、范围和人工复测。

```go
policy := repeat.Policy{Classify: func(r repeat.Result) repeat.Fact {
    if r.Call.Name != "lookup" {
        return repeat.Fact{}
    }
    return repeat.Fact{
        Operation: string(r.Call.Arguments),
        Outcome:   r.Content,
        Progress:  "catalog-v1",
    }
}}
opts := reins.RunOptions{DecisionHint: policy.Hint}
```

仅观察时，可在 [`DecisionHint`](execution.md#单步系统提示) 回调中调用 `policy.Detect(d.Messages)`，按 `d.RunID` 记录信号并返回空串。需要统计最后一步时，可在 Run 结束后另对 `result.Messages` 调用 `Detect`。没有下一次决策时不会专门调用提示回调。

直接使用 [`policy.Hint`](../repeat/hint.go) 时，只有确认的重复才会得到一次系统提示。提示只包含重复模式、次数、剩余决策数和可选行动。应用可结合独立证据再给出整包验证状态，不能把一次重复当作任务完成。模型仍可继续执行，原有步数、Token 阈值和权限检查保持有效。收到用户插话时省略本次提示，之后从该插话重新计数。

提示基于裁剪前的本轮消息，和 `PrepareMessages` 可以同时使用。应用需在窗口中为后加的系统文本预留空间。恢复时重新提供相同的 `DecisionHint`，并用 `Revision` 绑定分类规则和阈值。已完成批次的结果保留在检查点中，按相同顺序重算就能区分首次达到阈值和持续重复，无需保存已提示列表或读取 Trace 正文。只对同一个 Run 保留应用的进展记录。

## 离线复验

```sh
go test -count=1 -v ./repeat
go test -count=1 -v -run '^TestRepeat(Diagnostics|Finish)$' ./benchmarks/coding
```

[本地 HTTP 服务](../repeat/http_test.go)检查实际系统指令、裁剪后的历史、重试、用户复测和预算边界。[并行用例](../repeat/parallel_test.go)改变工具完成顺序并在同一会话再次运行。[跨进程用例](../repeat/resume_test.go)分别在达到阈值前和发出提示后等待审批，以独立进程恢复，和连续运行逐字节比较模型请求与工具执行记录。
