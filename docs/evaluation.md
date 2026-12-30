# 单次运行的离线评测

`github.com/neobinary997/reins/eval` 只依赖标准库和 `trace`。应用传入已有记录、用例和证据，评测框架不会请求模型、调用工具或解析外部引用。保存的记录可以重复评测。验证新的模型或提示词仍需重新运行任务。

需要对比两版 Agent 时，保留每份报告的用例 ID 和运行 ID，再按[实验清单逐例比较](experiments.md)。单次评测允许省略用例 ID，比较时需要它来配对。

## 先读一份报告

从仓库根目录运行[包外示例](../eval/example_test.go)。示例使用合成数据，下面是 Go 示例测试校验的输出。

```sh
go test -run '^ExampleEvaluate$' -count=1 -v ./eval
```

```text
run-42 completed
compatibility fail
instruction insufficient_evidence
input_token_limit pass
```

第一行来自 Run 的停止原因。独立的兼容性报告显示测试失败。由于没有保存模型输入，无法判断第一轮的系统指令是否与用例要求一致。输入用量完整，所以预算检查仍可判定通过。

## 准备输入

向 `eval.Evaluate(ctx, input, checks...)` 传入一个 `eval.Input`。

| 字段 | 用途 |
| --- | --- |
| `Trace` | 带运行 ID 的 [Trace v1](design.md#trace-v1)，可直接传 `result.Trace` 或从 JSON 读取 |
| `Case` | 可选的用例 ID、输入和自定义条件。原始用例输入本身无法证明某条指令实际发给过模型 |
| `Evidence` | 应用提供的外部证据列表，例如已读取的测试报告。每项带有匹配的 `RunID`、名称和 `trace.Content` |

**评测整次运行前，先确认运行已经结束。** 单独调用 `Evaluate` 可以检查 [`trace.Paused` 的快照](checkpoints.md#事件与-trace)，[批量执行](batch.md#暂停与批量执行)会拒绝暂停快照。暂停时 `InputComplete` 只说明截至当时的输入用量完整。例如预算为 4 个 Token，暂停时已用 3 个，`InputTokenLimit(4)` 会通过。恢复后再用 3 个，对同一 Run 的终态 Trace 重评就会失败。保存报告时按 Run ID 更新，避免把暂停和恢复算成两次运行。

证据的 `RecordID` 留空表示整次运行，也可指定唯一的 Step、ModelCall、Attempt 或 ToolCall 记录 ID。不要用模型提供的 `CallID` 代替记录 ID。证据名称在同一范围内必须唯一。若 Trace 只有 Artifact 引用，由应用读取并核对内容后传入。检查可用 `input.EvidenceText(name, recordID)` 获取该范围内的完整内嵌文本。

即使没有外部证据，`Evaluate` 也会[核对记录归属](../eval/evidence.go)。旧记录可以省略父 ID。若子记录声明的父 ID 与所在记录的 ID 都非空却不一致，例如 `Step.RunID` 指向另一次运行，`Evaluate` 会在执行任何检查前返回包装了 `eval.ErrInvalidInput` 的错误。

`eval.CompleteText` 对未产生、未采集、已脱敏、只有引用或旧记录缺失状态的正文返回 `ok == false`。完整保留的空字符串返回 `ok == true`。若其他证据足以判断，可以单独使用它们。

部分 Trace v1 只保留了已产生的模型输入、回复或工具请求，模型调用的其他字段可能缺失。这些证据仍计作该步的一次模型调用。没有 Attempt 明细时用量不完整，不能据此通过预算检查。空步骤和确定在模型启动前取消的步骤不计调用。如果全部调用明细都已丢失，但最终答复或停止原因能证明调用发生过，仍将用量标为不完整，调用次数只统计可见记录。

Step 在 Run 内从 1 编号，Attempt 在每次模型调用内重新从 1 编号。非零编号与记录顺序不符时，输入和输出用量均标为不完整。编号连续时也会核对执行结果。

- 后续步骤或本步的成功、失败状态能证明模型已调用，但该步的调用明细已丢失。
- 模型回复已被接受，或因 `invalid_response` 停止且仍有模型的 `FinishReason`，可见尝试却全部失败或取消。例如只保留了首次超时，丢失了收到截断回复的重试。尝试缺少状态时，留存的 `ErrorKind` 仍能证明请求出错。
- 最后可见的步骤无法解释 Run 的结束。例如成功的工具步骤之后应该还有最终答复、模型错误、无效回复或检查错误。步数耗尽和两步之间取消可以直接发生在成功的工具步骤之后。

上述缺口都只影响完整性，汇总仍累计可见记录，已知小计超限仍判失败。旧记录省略编号或状态本身不代表明细缺失。需要判断“首次请求”的检查应另外核对编号和请求结果，无法确认时返回证据不足。

## 编写检查

每项 `eval.Check` 有唯一名称和一个接收 `context.Context`、`eval.Input` 的 Go 函数。按传入顺序执行，各自收到独立快照。每项检查先判断证据是否足够，再返回带非空 `Reason` 的 `eval.Verdict`。

| 观察 | 返回 |
| --- | --- |
| 验收条件满足 | `eval.Pass` |
| 证据明确违反验收条件 | `eval.Fail` |
| 必要数据缺失，无法下结论 | `eval.InsufficientEvidence` |
| 检查本身无法完成，例如报告格式损坏 | 返回非空 Go 错误 |

SDK 提供两项[内置检查](../eval/checks.go)。

- `eval.OutputEquals(want)` 精确比较 `Trace.Output` 中完整保留的内嵌文本。默认 Trace 不采集正文，即使应用拿到了 `result.Output`，这项检查也会返回证据不足。需要比较时，可像[执行控制示例](../run_example_test.go)一样只保留最终答复。
- `eval.InputTokenLimit(limit)` 检查输入 Token 总量是否小于或等于给定上限。部分用量未知时，已知小计超限仍判失败，否则返回证据不足。负上限会产生单项检查错误，记入 `Report.Errors`。旧记录缺少尝试明细时沿用[用量统计规则](execution.md#统计尝试与用量)。

## 处理结果与错误

- `Report.RunID` 和 `CaseID` 标识来源。`Summary` 是原始记录的计数、耗时和用量汇总。`Results` 保存各项结论，应用自行决定整体是否达标。
- `Report.Errors` 单独列出检查名和错误。函数返回错误、结论无效或发生同步 panic 时，该项没有任务结论，其他项继续执行。同步 panic 转为 `eval.ErrCheckPanic`。即使顶层错误为 nil，也应检查这个列表。
- `in.Validate()` 可单独校验 Trace 版本、运行 ID、记录归属和证据绑定。[批量执行](batch.md)在采集外部证据前先校验 Trace。
- `eval.Evaluate` 会校验输入、检查名和检查函数。输入无效、检查名为空或重复、缺少检查函数时，在执行任何检查前返回包装了 `eval.ErrInvalidInput` 的错误。取消时停止调度并返回已有报告和上下文错误。检查函数需要协作响应取消。
- 自定义检查是应用代码，应只读取已有证据。快照隔离不能阻止函数自行访问外部系统。报告 JSON 不写入原始错误，检查名和理由会原样保留，请勿放入敏感正文。
