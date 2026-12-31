# 执行控制与 Trace 接入

[最小示例](../example_test.go)演示默认执行路径。[执行控制示例](../run_example_test.go)演示如何限制步数、拒绝写入、观察事件并只保留最终答复。两者都使用预设模型。

## 接入自定义模型和工具

将一个 `reins.Model` 和零个或多个 `reins.Tool` 传给 `reins.New(model, tools...)`。模型需要名称和 `Generate` 函数。工具需要唯一的非空名称和 `Execute` 函数，可在 `Definition.Parameters` 中提供 JSON Schema。注册时只检查参数定义的 JSON 语法。

每步最多调用一次 [`Generate(ctx, req)`](../model/model.go)。调用成功时，适配器通过 `Reply.FinishReason` 明确表示下一步动作。

| 返回的回复 | Loop 的处理 |
| --- | --- |
| `reins.FinishStop`，没有工具请求 | 将 `Text` 作为最终输出 |
| `reins.FinishToolCalls`，有一个或多个请求，每个 ID 非空且在本批内唯一 | 保留本轮文本，默认按请求顺序串行处理工具，按 ID 配对结果 |
| 截断、结束原因与请求不匹配、缺少或重复 ID | 整批不执行，无效回复不进入历史。可用 `errors.Is(err, reins.ErrInvalidResponse)` 判断 |

批次通过校验后，Loop 逐项检查工具名是否已注册、参数是否为合法 JSON，再调用可选的 `CheckTool`。工具的 `Execute` 负责解码和业务校验。未注册、JSON 损坏、策略拒绝和普通执行错误分别产生 `unknown_tool`、`invalid_arguments`、`rejected` 和 `tool_error`，其余请求仍可执行。即使返回普通错误，`Execute` 返回的字符串也会交给模型，原始 Go 错误不会。参见[工具失败与整批校验测试](../internal/loop/tool_failure_test.go)。

### 有限并行

设置 `RunOptions{ToolParallelism: 2, ParallelTools: []string{"read"}}` 允许同一批里连续且已列名的调用分组重叠。应用必须确认这些调用彼此独立、实现可并发，包括重复调用同一工具的情况。上限为零或一、名单为空时仍串行，负值无效。选项按执行段提供，恢复时省略会回到串行。

检查和启动通知按请求顺序发出。检查下一项时前面的工具可能仍在运行。达到上限、遇到名单外工具或需要暂停时，先收齐前一组结果。已经启动的工具必须协作退出，SDK 会等待它们返回。完成事件和历史按请求顺序交付，实际完成时间见 Trace。参见[并行与中断测试](../internal/loop/parallel_test.go)。

### 工具进度

`ToolRequested` 表示模型已经请求，`ToolStarting` 时仍可能取消。工具可在进入函数时调用 `reins.ReportToolProgress(ctx, "开始查询")`，随后按需发送部分输出。应用在 `RunOptions.OnToolProgress` 接收 Run、Step、调用 ID、工具名和文本。该通知来自已启动的工具。未上报进度时，实际启动看 Trace 的 `StartedAt`，结束看 `ToolFinished`。参见[进度示例](../progress_test.go)。

只在执行期间使用工具收到的上下文上报。未订阅、空文本、取消后或返回后的上报会被忽略。进度和 Observe 在同一次执行中串行、同步交付，慢回调会阻塞工具，不要在回调里等待工具结束或递归上报。与其他业务回调共享状态时仍需同步。正文由应用自行脱敏，进度不进入 Trace 或会话，最终结果由工具返回。

### 用结构体声明参数

[两个可运行示例](../typed_tool_test.go)展示了 `reins.NewTool(name, description, func(context.Context, T) (string, error) {...})`。它生成 Schema 并返回普通 `Tool` 和构造错误。T 为扁平结构体，所有字段必须导出，类型限内置 `string`、`bool`、`int`、`float64`。用 `description` 标签说明字段，`json` 标签指定名称，缺省用 Go 字段名。默认必填，`omitempty` 表示可省略，省略时取零值。嵌入、同名、忽略字段和其他标签选项会导致构造失败。

解码严格区分大小写，拒绝未知或重复键、缺少必填项、null、错误类型及数值溢出。合法 JSON 在工具内部解码失败时返回空内容和错误，Loop 记为 `tool_error`，业务函数不会执行。取值范围等业务条件由函数检查。更复杂的参数仍可直接定义 `Tool`。

## OpenAI 适配器

将 [`openai.New`](../providers/openai/openai.go) 返回的 `reins.Model` 传给 `reins.New(model, tools...)`。适配器使用标准库，支持 [Chat Completions](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create) 的文本和函数工具调用，默认一次返回，可按次开启[流式输出](#流式输出)。应用显式传入配置，适配器不会自行读取环境变量。

在 [README 的完整示例](../README.md#在-go-应用里使用-reins)中导入 `os` 和 `github.com/neobinary997/reins/providers/openai`，将 `model := reins.Model{...}` 替换为以下代码。`openai.New` 只检查配置，调用 `Run` 时才会发送真实请求，可能产生费用。

```go
model, err := openai.New(openai.Config{
	APIKey: os.Getenv("OPENAI_API_KEY"),
	Model:  os.Getenv("OPENAI_MODEL"),
})
if err != nil {
	log.Fatal(err)
}
```

| `openai.Config` 字段 | 用法 |
| --- | --- |
| `Model`、`APIKey` | 必填。选择能处理任务所需工具的模型。密钥只发给配置的服务，避免打印配置 |
| `BaseURL` | 默认 `https://api.openai.com/v1`。自定义地址应包含服务要求的路径前缀，适配器追加 `/chat/completions`。使用 HTTPS，本地回环测试也可用 HTTP。不接受用户信息、查询参数或片段，不跟随重定向 |
| `HTTPClient` | 可选，沿用其 Transport、Jar 和 Timeout。默认使用标准库的默认传输，未设单次请求超时。建议用 `context.WithTimeout` 限制整次 Run |

每轮发送系统指令、消息历史和工具定义。工具参数保留为字符串，交给执行循环校验。失败的工具结果带上错误类别和允许模型读取的内容。适配器不重试，每次 HTTP 调用报告一次 Attempt。默认端点的提供商记为 `openai`，自定义服务记为主机名。响应未指定实际模型时沿用请求模型。输入、输出用量分别来自 `prompt_tokens` 和 `completion_tokens`，缺失时保持未知。

非 2xx 响应可用 `errors.As` 提取 `*openai.HTTPError` 并读取 `StatusCode`，错误中不附带响应正文。传输错误、JSON 解码失败或响应超过 16 MiB 时，模型调用失败。解码成功后，截断、缺失唯一答复或工具批次不合法时，Loop 以 `trace.InvalidResponse` 停止，不执行该批工具。

即使重定向的 Location 损坏，适配器也只返回 HTTP 状态错误，不在错误中回显该头值。唯一答复中的工具批次损坏时，Trace 仍保留可识别的 `length` 或 `tool_calls`，整批不进入执行和历史。

[离线示例](../providers/openai/example_test.go)和[多轮工具测试](../providers/openai/integration_test.go)使用本地 HTTP 服务。当前范围不含 Responses API 和厂商特有的推理字段回传。第三方端点需要单独验证兼容性。

## 配置一次运行

`agent.Run(ctx, input)` 等价于传入零值选项的 `agent.RunWith(ctx, input, reins.RunOptions{})`。选项只影响本次运行。复用同一 Agent 并发运行时，应用负责保证共享的模型、工具和回调自身并发安全。

| RunOptions 字段 | 行为 |
| --- | --- |
| `MaxTokens` | 单次 Run 的输入加输出 Token 阈值，零关闭，负数在启动前拒绝。当前请求可能超出阈值，见[统计尝试与用量](#统计尝试与用量) |
| `MaxSteps` | 零值使用 20，正整数指定上限，负值在启动前报错。最后一步给出最终答复则正常结束。若请求工具，仍可等待审批，整批处理完后以 `trace.StepLimit` 停止且 Go 错误为 nil |
| `System` | 每轮通过 `Request.System` 传给模型，不追加到历史 |
| `History` | 直接调用 `agent.RunWith` 时传入以往的消息。使用 Session 时留空 |
| `PrepareMessages` | 可选的[逐步消息准备](#模型输入的采集边界)，保留完整历史 |
| `DecisionHint` | 每批工具后可为[下一次决策](#单步系统提示)追加临时系统指令，交付新插话时省略 |
| `Steering` | 每个 Run 独占的[插话队列](#运行中插话)，可在等待审批时追加 |
| `ParallelTools`、`ToolParallelism` | 独立工具名单和[并发上限](#有限并行)，默认串行 |
| `OnToolProgress` | 同步接收工具主动发送的[进度](#工具进度)，不写入历史 |
| `RejectionReason` | 可选的[拒绝说明](checkpoints.md#可选的拒绝理由)，会发给模型 |
| `CheckTool` | 对已注册且参数为合法 JSON 的请求，按顺序传入独立副本。缺省放行。`false, nil` 拒绝该调用，模型可继续处理。配置检查点后可直接返回 `reins.ErrApprovalRequired` 请求审批。其余错误以 `trace.CheckError` 停止。工具负责校验参数语义 |
| `Checkpoints` | 可选的[检查点存储](checkpoints.md)，接收原始上下文，支持工具审批前暂停和跨进程恢复 |
| `PauseAfterStep` | 设为 `true` 时必须提供 `Checkpoints`，否则启动前报错。本段执行完成工具批次且仍有下一步预算时暂停 |
| `Revision` | 可选的应用版本标识，用于约束恢复时的实现、环境或策略版本 |
| `Observe` | 同步接收只含执行事实的事件。回调会阻塞执行，应尽快返回 |
| `OnTextDelta` | 同步接收每步的原始文本片段，默认关闭。仅供预览，可能包含敏感内容 |
| `Capture` | 受信任的正文采集函数，默认关闭 |
| `Metadata` | 启动时复制的字符串标签，例如用例 ID 和策略版本。原样写入，不经过正文脱敏 |

## 流式输出

在 Agent 或 Session 的 `RunWith` 上设置 `RunOptions.OnTextDelta`。在 [README 的完整示例](../README.md#在-go-应用里使用-reins)中，将调用 `agent.Run` 到打印结果的几行换成下面的代码。预设模型一次交付完整文本，OpenAI 适配器会边接收边交付。也可以运行[离线图书查询示例](../README.md#流式输出)体验分段输出。

```go
result, err := agent.RunWith(ctx, "怎么运行测试？", reins.RunOptions{
	OnTextDelta: func(_ context.Context, d reins.TextDelta) {
		fmt.Print(d.Text)
	},
})
fmt.Println()
if err != nil {
	log.Fatal(err)
}
fmt.Println(result.Trace.StopReason, result.Trace.Summary().Steps)
```

若要在 `Resume` 后继续接收预览，恢复时重新提供回调，已交付的片段不会重发。回调收到当前上下文和 `reins.TextDelta{RunID, StepID, Text}`。它在 `ModelStarting` 之后、`AttemptReported` 和 `ModelFinished` 之前按顺序同步执行。慢回调会延迟读取后续数据，取消运行时也需要回调配合返回。

- **界面展示**　按 `RunID` 和 `StepID` 追加非空文本。每步可能先有正文，再请求工具。片段边界由模型提供，不保证与 Token 一一对应。回调不包含工具参数或推理字段，正文不写入 `Observe` 或默认 Trace。
- **确认与中断**　以 `Result.Messages` 中的完整回复为准，最终答复见 `Result.Output`。断流、取消或校验失败时，界面应清掉或标明未确认的预览，不能将它追加到历史。若取消与完整回复同时到达，沿用[中断规则](design.md#历史追加与中断)。
- **自定义适配器**　`Generate` 可在 `req.OnTextDelta != nil` 时，同步、顺序调用 `req.OnTextDelta(text)`，成功后仍返回完整 `Reply`。发送片段后不要重试，不要在返回后调用。若一步没有发送任何非空片段，Loop 在收到通过校验的非空正文后交付一次，取消后跳过。参考[可运行示例](../run_example_test.go)。新字段不参与请求 JSON 编码。按位置构造 `Request` 或 `RunOptions` 的调用方需改用具名字段。

内置 OpenAI 适配器发送 `stream: true` 和 [`stream_options.include_usage`](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create)，逐个读取 SSE 事件。它按[工具索引](https://developers.openai.com/api/docs/guides/function-calling#streaming)拼接参数，收到 `[DONE]` 后才将回复交给 Loop 校验。累计读取上限为 16 MiB，包含事件格式开销。一次 HTTP 请求只记一次 Attempt，保留已收到的用量，缺失时标为未知。

连接提前关闭、事件解码失败或分片冲突时以 `trace.ModelError` 停止。流正常结束但回复缺少结束原因、被截断或未通过整批校验时以 `trace.InvalidResponse` 停止。两种情况都不会执行本步工具，也不会自动改用非流式请求。参见[本地流式工具与中断测试](../providers/openai/stream_integration_test.go)。

## 读取运行结果

先看 `err` 和 `result.Trace.ID`。历史校验失败、步数上限为负或在 Session 中排队时取消都不会启动 Run，返回的运行 ID 为空。已启动的 Run 即使出错也会返回已有消息和 Trace。用 `result.Trace.StopReason` 区分停止原因。

| 停止原因 | Go 错误 | 含义 |
| --- | --- | --- |
| `trace.Completed` | `nil` | 模型给出最终答复，任务是否达标由应用判断 |
| `trace.TokenLimit` | `nil` | 已知用量达到阈值，保留已配对的工具结果，不再调度下一次模型请求 |
| `trace.UsageUnknown` | `nil` | 启用阈值后无法确认还有余额，保留已知用量 |
| `trace.StepLimit` | `nil` | 最后一步已处理完工具请求，尚未取得最终答复 |
| `trace.ContextCanceled` | 运行时包含上下文错误，明确终止暂停成功时为 `nil` | 运行被取消或超过截止时间，可能已收到完整答复 |
| `trace.PreparationError` | 准备回调错误或 `reins.ErrInvalidHistory` | 消息准备失败，保留此前的步骤和完整会话 |
| `trace.ModelError` | 模型返回的错误 | `Generate` 调用失败 |
| `trace.InvalidResponse` | `reins.ErrInvalidResponse` | 模型返回的回复未通过整批校验 |
| `trace.CheckError` | 包含检查函数的错误 | `CheckTool` 出错，本次和后续工具都未启动 |
| `trace.AwaitingApproval` | `nil` | 正等待人工审批，`result.Pause.Call` 为待审工具请求 |
| `trace.StepPaused` | `nil` | 已保存完整工具步骤，`result.Pause.Call` 为空 |
| `trace.CheckpointError` | 包含保存失败的错误 | 无法保存检查点，停止调度，保留已发生的结果 |

遇到 `result.Pause != nil` 时，用[检查点 ID 继续本次运行](checkpoints.md#查看和恢复)。此时 `result.Messages` 为空，Session 不追加本轮消息。以下关于历史追加的说明适用于已结束的运行。

通过 `context.Context` 取消运行或设置截止时间。已启动的操作需要协作退出。可用 `errors.Is` 检查原因。根据[中断规则](design.md#历史追加与中断)核对已发生的写入，结果未知时不要自动重放。

若 `CheckTool` 返回时上下文已取消，按取消停止。否则，检查错误一经确认，本次 Run 的停止原因和同批后续未执行请求的 `InterruptedBy` 均为 `trace.CheckError`。在采集检查错误或交付该批工具结束事件时发生的取消不会改变这一归因，返回的 Go 错误同时保留检查错误和上下文错误。已有 Trace 仍按原记录读取。

## 会话与历史快照

用 `agent.NewSession()` 为每段独立对话创建一个 Session，调用 `session.Run` 或 `session.RunWith` 时只传新输入。每次 Run 都从第 1 步开始，预算、用量、系统指令和回调仅对本次运行有效。参见[可运行示例](../session_example_test.go)。

- `session.History()` 返回按追加顺序排列的 `[]reins.Turn` 深拷贝。每个 Turn 的 `RunID` 等于对应的 `result.Trace.ID`，`Messages` 是该次运行新增的消息。Session 在内存中保留完整正文，不保存 Trace。应用负责会话生命周期、持久化与 Trace 保留策略。
- 同一 Session 从读取历史到追加消息串行执行。等待期间取消会直接返回上下文错误，不创建 Run，也不产生事件或追加历史。已暂停的会话需先调用 `session.Resume`。不同 Session 可以并行。
- 回调中可以读取已提交的历史。暂停期间只可见此前的 Turn。当前 Turn 在 Run 最终结束后一次性追加，因此 `RunFinished` 回调中还看不到本次追加。不要在回调内同步等待同一 Session 的下一次运行。

从存储读回已提交轮次后，用 `session, err := agent.RestoreSession(turns)` 恢复独立快照。空历史等同于新会话。每轮需要唯一、非空的 UTF-8 Run ID，以用户输入开头，工具调用在轮内配对。只有用户输入的中断轮次、结果未知以及参数内容损坏的已配对调用都能保留。结构错误返回 `reins.ErrInvalidHistory`（用 `errors.Is` 判断）。应用须核对历史来源和访问权限。恢复待审批的运行仍需在空会话上用检查点调用 `Resume`。

如果应用**自行管理历史**，把以往消息传给 `agent.RunWith(ctx, input, reins.RunOptions{History: history})`。即使运行中断，也只需把 `result.Messages` 追加一次，其中已经包含本次用户输入。传入的工具请求与结果必须在同一批次按 ID 一一对应。缺失或重复配对、未知角色和同时指定托管会话与非空历史，都会在启动前返回可用 `errors.Is(err, reins.ErrInvalidHistory)` 判断的错误。

运行中断后仍可追问。已启动的运行即使返回错误，Session 仍会保存本次输入和已接受的完整消息。工具结果的 `Source` 为 `tool` 或 `loop`。查看 `ErrorKind` 和 `InterruptedBy` 可区分未执行（`not_executed`）和结果未知（`outcome_unknown`），并确认中断原因。SDK 不会重放历史中的调用。下一次运行会把历史发给模型，启用模型输入采集时要考虑历史中的敏感内容。

自管持久化时，损坏的工具参数会让直接序列化 `result.Messages` 或 `session.History()` 失败，合法 JSON 中的空白也可能被重写。[历史编解码示例](../history_codec_example_test.go)将每批消息的参数按字节保存，恢复后再交给 `RunWith`。存储 Session 时另存各 Turn 的 Run ID。该示例使用独立的应用格式，包含原始正文和参数，Base64 不提供脱敏或加密。

## 运行中插话

每个 Run 独占一个 `var q reins.Steering`，给 `RunWith` 和后续每次 `Resume` 传 `RunOptions{Steering: &q}`。用 `withdraw := q.Submit("只补测试")` 排队，`withdraw()` 返回是否成功撤回，`q.Pending()` 列出未交付消息。不要把同一队列交给其他 Run。暂停期间可以继续提交，尚未交付的内容由应用保存，检查点只包含已经进入历史的消息。

每批工具结果配对后，在下一次调用 `Generate` 时按提交顺序领取一次，作为用户消息加入本轮。交付以调用模型为准，模型出错仍保存这些消息。因此合法中断轮次也可能以工具结果后的用户消息结尾。若没有下一次决策，消息留在队列，包括与运行结束同时到达的插话。插话不增加预算，也不能阻止同批已获准的操作。需要立刻停止时取消运行或调整后续权限检查。参见[插话与撤回测试](../steering_test.go)。

## 单步系统提示

[`RunOptions.DecisionHint`](../decision_hint_test.go) 只在一批工具处理完、仍有下一步预算且消息准备成功时调用。参数 `DecisionInput` 包含 Run ID、本次运行未裁剪的消息副本和含本步在内的剩余步数。首步、等待审批、步数耗尽或 Token 预算停止时不会为此多发请求。

返回空串可只观察。非空文本追加到本次 `Request.System`，有原指令时以空行分隔。提示不进入用户消息、会话历史或下一次系统指令。回调只能生成可信的系统文本，避免将工具正文和模型参数拼入其中。若在真正调用模型时领取到新插话，则丢弃这条提示，保留原系统指令和用户消息。回调生成提示不代表提示已经发出。启用 `ModelInput` 采集时可从最终请求快照核对。

`PrepareMessages` 看到的是合并历史，不能仅凭消息区分轮内插话和中断后的追问。适配器只看到整理后的请求，也可能看不到比较所需的工具结果。因此单步提示独立获取原始事实，在准备结束后追加。使用窗口时，在 `Reserve` 中给提示留出空间。恢复时需保持提示开关一致，用 `Revision` 绑定策略实现和配置。

## 排队的后续任务

[应用队列示例](../followup_test.go)使用单个调度者维护每个会话的先进先出队列。应用可删除尚未开始的任务。等待 `RunWith` 或 `Resume` 返回，确认无错误且 `Trace.StopReason == trace.Completed` 后再取下一项。暂停、取消、失败或步数耗尽时保留队列，等应用明确决定。新任务使用新 Run ID、独立预算和已提交的历史，插话队列也应重新创建。不要从运行回调同步启动下一轮。

## 模型输入的采集边界

每一步，Loop 将运行前的历史和本次运行新增的消息按顺序合并，连同 `System` 和已注册的工具定义交给 `Model.Generate`。直接调用时可以在运行前选择传入的 `History`，保留完整的工具请求与结果配对。

给 `RunOptions.PrepareMessages` 提供函数，可在每次新决策前从完整请求副本选择消息、缩短长输出或手工摘要。只使用返回的消息，SDK 复制并校验工具配对，系统指令和工具定义仍用原值。准备失败或取消时不启动该步。暂停后需重新提供原策略，用 `Revision` 绑定实现版本。未交付插话在准备成功后、调用模型时追加一次，估算窗口时要预留空间。历史、检查点仍保存完整消息，应用负责来源校验和访问控制。

[窗口对照](../context_window_test.go)按请求 JSON 字节估算，丢掉旧读取会丢失改写前的示例，手工保留关键行可以找回。字节数、服务端上报的 Token 和未知用量分别记录。若应用另调模型摘要，需另行记录并合计该次用量。默认不压缩，也不据此推断实际节省。

开启 `ModelInput` 采集后，`ModelCall.Input` 对应准备完成并追加插话后交给 `Generate` 的请求快照。包装层或适配器对请求副本的修改不会写回历史或这份快照。例如，包装层只向下游转发最后一条消息时，采集内容仍可能包含全部历史。若需验证压缩后的指令或具体 HTTP 请求，由应用在转发处按需采集、脱敏，并按 Run ID 和记录 ID [关联外部证据](evaluation.md#准备输入)。

### 可选的请求窗口

将 [`window.Policy`](../window/policy.go) 的 `Prepare` 交给 `RunOptions.PrepareMessages`。以下[示例](../window/policy_test.go)只允许裁剪 `log` 的成功结果，保留首尾各一行和所有含 `ERROR` 的完整行。每段省略处都有标记。

```go
policy := window.Policy{
    Limit: 4096, Reserve: 512, Strict: true,
    Tools: map[string]window.Reducer{
        "log": window.Excerpt(1, func(line string) bool {
            return strings.Contains(line, "ERROR")
        }),
    },
}
opts := reins.RunOptions{PrepareMessages: policy.Prepare}
```

目标是 `Limit - Reserve`，示例为 3,584 个 SDK 请求快照 JSON 字节。估算包括系统指令、工具定义和全部消息。可用 `Estimate` 对请求副本估算 Token，此时上限与预留量也按 Token 填写。`Observe` 收到的 `Report` 分列处理前后的字节数、估值、目标和替换数量。预留量由应用按插话、提示、输出和适配器开销设置。实际输入仍取决于后续处理和厂商编码，服务端返回的用量单独见 `Result.Usage`。

未超目标时不调用裁剪函数。超出时按消息顺序处理，保留请求末尾刚收到的整批工具结果、失败和中断信息、用户消息及全部调用参数。工具名按批次内的调用 ID 匹配。应用可检查 `Result.Call` 和 `Index`，对重要结果返回空串跳过，其余返回摘录、摘要或可取回的引用。只接受 JSON 字节减少且估值不增加的替换，达到目标就停止。不要把需要原样保留的审批凭据或写入确认列入可裁剪范围。

仍超目标时默认返回已处理的消息，应用可检查 `Report.After > Report.Target`。严格模式返回 `window.ErrTooLarge`，沿用 `preparation_error`，不开始该步或消费待交付插话。估算或裁剪函数报错时，两种模式都会停止。每步都从完整历史重新准备，回调应可重复执行。恢复时重新提供相同配置、回调和权限范围。[本地 HTTP 测试](../window/run_test.go)核对审批前后的请求、后续追问和严格模式失败。

## 对照事件和记录

事件按单次运行内的发生顺序交付，使用 `RunID`、`StepID` 和 `RecordID` 定位记录。模型适配器返回后，Loop 按报告顺序发出 `AttemptReported`，随后发出 `ModelFinished`。事件时间表示交付时刻，提供商请求的时间见 Attempt。

同一回复的所有 `ToolRequested` 先于该批工具执行。`ModelStarting` 和 `ToolStarting` 在最后一次取消检查前发出。观察者此时仍可取消，实际是否启动以记录的 `StartedAt` 为准。被拒绝的请求有 `ToolFinished`，没有 `ToolStarting`。

暂停时发出 `RunPaused`，恢复时发出 `RunResumed`，两者的 `StopReason` 均为该次暂停原因。等待审批时当前 Step 尚未发出 `StepFinished`，步骤交接时该事件已经发出。只有 Run 结束才发出 `RunFinished`。参见[审批事件顺序测试](../checkpoint_test.go)。

## 统计尝试与用量

设置 `reins.RunOptions{MaxTokens: 100}` 后，首次使用 60、第二次使用 40 或 55 时，第二次的最终回答仍正常交付。如需工具，仍按原权限、审批和配对规则处理整批。随后若还需要模型决策，SDK 在交接、准备消息和领取插话之前停止。步数耗尽、取消和执行错误保持原终态。见[调用示例和审批恢复](../token_budget_test.go)、[本机 HTTP 请求计数](../internal/loop/token_budget_test.go)。

`result.Trace.MaxTokens` 保存本次阈值，未设置的旧 Trace 默认为零。已知小计满足 `u.InputTokens >= limit - u.OutputTokens` 时即可确定达限，即使另有用量缺失。只有两方向都完整且尚未达限时，才可用 `limit - u.InputTokens - u.OutputTokens` 算剩余额度。一次模型调用内部的尝试与重试都可能跨过阈值，实际费用仍取决于服务端。

已有步骤交接的应用可在每次 `StepPaused` 返回时检查余量。参见 [80% 一次性提醒示例](../token_budget_test.go)，两次工具请求和一次回答共调用模型三次，提醒本身不发起请求。跨进程应用若要避免重复提醒，应自行按 Run ID 保存已提醒状态。

模型适配器将实际观察到的请求按时间顺序放入 `Reply.Attempts`，包括失败和重试。即使 `Generate` 返回错误，也应同时返回已有尝试。每次填写实际提供商、模型、起止时间和该次错误。时间未知时保留零值。一次尝试超时可用 `context.DeadlineExceeded` 标识。内核不代为重试，也不为未报告的请求推测次数。

- `result.Trace.Summary()` 直接读取明细。模型重试增加 `Attempts`，不消耗额外 Step。`ToolCalls` 统计请求，`ToolsStarted` 统计实际启动数。运行耗时由起止时间计算。
- `InputTokens` 和 `OutputTokens` 用指针区分未知与已知的零。汇总包含失败尝试的已知用量。分别检查 `result.Usage.InputComplete` 和 `OutputComplete`。缺失、负数或溢出都会令对应方向不完整，溢出时保留 int64 上限。
- [重试测试](../internal/loop/attempt_test.go)将 4 步、5 次请求尝试、4 次工具调用的 Trace 写成 JSON 再读回，离线汇总无需调用模型或工具。

## 保存证据

默认不记录正文。设置 `Capture` 后，函数可访问原文，应用按 `CaptureItem.Kind` 选择保留范围。模型输入和回复使用 JSON，可能再次包含工具参数、工具结果和历史消息，应一并考虑脱敏。非法 JSON 参数在模型快照中以 `InvalidArguments` 保存原始字节的 Base64 表示。错误原文在产生它的模型、尝试或工具记录上采集。

- 内容未产生时标为 `trace.NotProduced`。关闭采集或回调返回零值时，已产生的内容标为 `trace.NotCaptured`。
- 返回 `trace.Content{State: trace.Redacted, Text: filtered}` 保存应用脱敏后的文本。完整保留时使用 `trace.Complete`。填写 `Ref` 后只保存外部引用，SDK 不读取引用。
- 在返回的 `result.Trace.Artifacts` 中追加 `trace.Artifact` 可关联外部报告。所属 Run 提供运行 ID，可用 `RecordID` 进一步指向某个步骤或调用。标签、标识符和引用中不要放敏感内容。

## 兼容性

### Go API

根模块 v0.3.0 仍支持 Go 1.22 及以上版本。升级时请核对[新增选项和停止原因](releases/v0.3.0.md#从-v020-升级)。兼容范围包括根包 `reins`、`model`、`trace`、`eval`、`batch` 和 `providers/openai` 的导出 API。示例、基准任务、命令行工具及其归档格式独立演进。

v0.2.0 新增的[可选集成模块](releases/v0.3.0.md#安装发布版本)单独发布，使用 `otel` 或 `langfuse` 包时需要 Go 1.26 或更高版本。仅升级根模块不会引入这些依赖。升级前若有待恢复的运行，请先核对[检查点兼容范围](#检查点)。

- 同一小版本内，补丁版本保留已有公开调用方式和文档约定的行为。修复偏离契约的缺陷时，在更新日志中说明可观察的变化。
- 在 `v0.x` 阶段，后续小版本可能需要调整代码。若有不兼容变更，发布说明会列出受影响的接口和迁移步骤。
- 用字段名构造公开结构体，例如 `reins.RunOptions{MaxSteps: 8}`。新增可选字段可能影响按位置构造的代码。处理状态和停止原因时，为未来新增的值保留分支，避免将未知状态当成成功。

### Trace v1

[Trace 的版本](design.md#trace-v1)由 `trace.Run.Version` 标识，独立于 Go 模块版本。支持 v1 的新读取方应能读取符合契约的旧 v1 记录，保留已有字段的含义、步骤与尝试的计数规则。新增可选字段时会说明缺失值的含义。若必须改变已有含义，则使用新的 Trace 版本并说明迁移方式。

旧记录缺少 `Attempts` 时，可见尝试数为零，有模型调用的用量标为不完整。旧记录缺失的内容状态代表没有证据。[历史记录测试](../eval/checks_test.go)会核对依赖这些证据的检查返回 `insufficient_evidence`。当前 `eval.Input.Validate` 拒绝版本号不为 1 的记录。自定义读取方应先检查版本，允许 v1 增加可选字段。

### 检查点

当前开发版仅在启用 `MaxTokens` 时写入格式 2 的检查点，以便旧进程拒绝无法执行的预算。关闭时沿用格式 1。Trace 仍为 v1，处理 `stopped` 时新增 `token_limit` 与 `usage_unknown` 两个原因。启用前请同步更新可选导出器。

检查点保存继续执行所需的私有状态，格式独立于 Trace v1。跨进程恢复以相同 SDK 版本和[匹配的运行配置](checkpoints.md#恢复条件)为支持范围，不承诺跨 SDK 版本恢复，包括补丁升级。应用实现或策略变更时，用 `RunOptions.Revision` 区分，防止旧审批在新环境下执行。

升级前先处理待恢复的运行，或保留原版本的执行进程和配置来完成这些运行。已领取的检查点不能再次领取。若外部写入结果未知，先核对业务系统，参见[存储与故障边界](checkpoints.md#存储与故障边界)。
