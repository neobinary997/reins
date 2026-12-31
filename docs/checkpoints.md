# 人工审批与跨进程恢复

长时间等待审批时，应用可以结束当前进程。Reins 把运行保存到应用指定的存储，返回一个检查点 ID。新进程用同一份模型和工具定义创建 Agent，查看请求，取得决定后继续原来的 Run。也可以在完成一批工具后主动交接给另一个进程。两条路径都不需要后台服务或常驻 goroutine。

[可运行示例](../checkpoint_example_test.go)用本地文件和预设模型模拟发布草稿。在仓库根目录运行以下命令，第二条命令会启动两个独立进程竞争同一个检查点。

```sh
go test -count=1 -run '^ExampleAgent_Resume$' -v .
go test -count=1 -run '^TestCheckpointResumeAcrossProcesses$' -v .
```

## 分进程体验

[命令行示例](../examples/approval/main.go)使用预设模型模拟预约一本书，不会访问真实图书馆或调用在线模型。每条命令结束后进程都会退出。先启动任务并查看申请。

```sh
dir=$(mktemp -d)
id=$(go run ./examples/approval -dir "$dir" start)
go run ./examples/approval -dir "$dir" inspect "$id"
```

确认看到 `reserve_book` 和书名后，运行下面两条命令。想拒绝时将 `approve` 换成 `reject`。同一 ID 只能决定一次。

```sh
next=$(go run ./examples/approval -dir "$dir" approve "$id")
go run ./examples/approval -dir "$dir" inspect "$next"
```

示例特意在工具步骤结束后再交接一次。用新 ID 继续，查看最终答复和累计工具执行次数。批准应为一次，拒绝应为零次，Run ID 与第一条申请的步骤 ID 前缀一致。

```sh
go run ./examples/approval -dir "$dir" continue "$next"
```

等待期间只需保存目录路径与当前 ID。换终端时重新设置对应变量。体验结束后可清理本次示例专用的临时目录。

## 请求审批

应用先创建私有目录，或指定一个由 SDK 创建的新目录。在通常的 [RunWith](execution.md#配置一次运行) 选项中加入存储和工具策略。

```go
opts := reins.RunOptions{
    Checkpoints: reins.FileCheckpoints{Dir: dir},
    Revision:    "publishing-v1",
    CheckTool: func(_ context.Context, call reins.ToolCall) (bool, error) {
        switch call.Name {
        case "publish":
            return false, reins.ErrApprovalRequired
        case "read":
            return true, nil
        default:
            return false, nil
        }
    },
}
result, err := agent.RunWith(ctx, "发布草稿", opts)
```

- 按原规则先检查工具是否注册、参数是否为合法 JSON。需要人工决定时，直接返回 `reins.ErrApprovalRequired`。其他错误（含包装后的错误）仍按检查失败处理。未配置存储时，请求审批也会以 `trace.CheckError` 停止。
- 先处理 `err`。成功暂停时 `result.Pause != nil`，记录 `result.Pause.ID`，将它与业务任务和审批人权限关联。普通 `Result` JSON 不包含 `Pause`。ID 只定位这一次暂停，不能用 Run ID 或工具调用 ID 替代。
- 同一批里前面已经执行的工具保留结果。待审批工具和后续请求都不执行，当前 Step 保持打开。暂停时 `Result.Messages` 为空，不追加半轮历史。等 Run 最终结束或中断，再使用包含整轮新增消息的 `Result.Messages`。

## 查看和恢复

`reins.InspectCheckpoint(ctx, store, id)` 只读，返回 `Pause`。界面应向有权限的审批人展示 `RunID`、`StepID` 和 `Call` 的工具名、调用 ID 与完整参数。参数是模型提供的未受信任内容。应用负责身份、授权、有效期、审计和业务条件复核。把决定绑定到查看过的检查点 ID，勿根据“最新一条请求”替换 ID。

```go
// Only after the application has obtained approval for this ID.
result, err := restarted.Resume(ctx, id, reins.Approve, opts)
```

| 暂停原因 | 查看结果 | 可用决定 | 继续位置 |
| --- | --- | --- | --- |
| `trace.AwaitingApproval` | `Call != nil` | `reins.Approve` | 用已保存的参数重新调用 `CheckTool`。直接放行或再次要求人工审批时才执行。当前策略明确拒绝或报错时仍拦截 |
| `trace.AwaitingApproval` | `Call != nil` | `reins.Reject` | 不调用该工具，补上 `rejected` 结果。按顺序检查余下工具，模型可在下一步处理拒绝 |
| `trace.StepPaused` | `Call == nil` | `reins.Continue` | 直接进入下一个 Step |
| 两种暂停 | 任意 | `reins.Cancel` | 结束整个 Run，保留已确认的结果，未启动调用各补一个 `not_executed` |

要结束暂停的运行，给 `Resume` 传入仍有效的上下文和 `reins.Cancel`，沿用原检查点的配置和领取规则。领取前上下文已取消会返回上下文错误，暂停点可重试。成功领取并终止时返回空错误，Trace 为 `canceled / context_canceled`，与运行期间取消共用终态。待审项不记人工拒绝，不再调用策略、模型或工具。事件依次为 `RunResumed`、尚未结束的各项 `ToolFinished`、未完成步骤的 `StepFinished`、`RunFinished`。托管会话提交后可以追问。取消无法撤销已发生的外部写入。

决定只作用于这一个检查点。每次恢复都要重新检查 `err` 与 `result.Pause`。同一批后面的请求可能再次暂停并返回新 ID。审批策略可能被调用多次，应保持无副作用。人工拒绝不会禁止模型提出新请求，新请求仍会经过策略。

### 可选的拒绝理由

默认拒绝结果为 `ErrorKind: "rejected"`、空正文。通过 `RunOptions.RejectionReason` 可按调用返回给模型看的说明，`manual` 仅在本次人工拒绝时为真。同步策略拒绝时也会调用，检查失败、终止、未执行时不会调用。应用应先告知用户，正文会进入工具结果、会话、后续检查点和模型请求，即使步数已用完也会保留。默认 Trace 和事件不含理由，显式采集模型输入时注意脱敏。

```go
opts.RejectionReason = func(_ context.Context, call reins.ToolCall, manual bool) string {
    if manual && call.ID == pending.Call.ID {
        return "只补测试"
    }
    return ""
}
result, err := restarted.Resume(ctx, id, reins.Reject, opts)
```

回调只对当前执行段有效。新检查点需重新绑定决定和说明。参见[策略拒绝和请求验证](../rejection_test.go)。

需要在完整步骤后交接时，设置 `PauseAfterStep: true` 并提供 `Checkpoints`，缺少存储会在启动前报错。此选项仅作用于当前一段执行，恢复时可关闭。

**步骤交接看整批请求是否已配对、是否还有下一步预算。** 工具被拒绝或返回普通执行错误时，模型仍可在下一步处理结果，因此也能交接。最终答复、步数耗尽、Token 预算阻止下一次决策、取消或导致 Run 终止的错误不会触发步骤交接。最后一步仍可在执行工具前等待审批，恢复并处理完整批后以 `trace.StepLimit` 停止。参见[最后一步审批](../checkpoint_test.go)和[步骤交接测试](../session_checkpoint_test.go)。

### 恢复条件

- 由同一 SDK 版本保存和恢复检查点。升级时如何处理仍在等待审批的运行，见[检查点兼容性](execution.md#检查点)。
- 使用同一份存储。模型名称、工具注册顺序、名称、描述、参数定义原始字节、`DecisionHint` 的启用状态和 `Revision` 必须相同。关闭提示时沿用旧的定义指纹，启用后旧版无法领取该检查点。SDK 无法比较函数实现、服务地址和外部资源版本。应用可用 `Revision` 明确绑定工具实现、租户环境和策略版本。
- 重新提供回调和新的上下文。原运行设置过 `CheckTool` 或 `PrepareMessages` 时，恢复必须再次提供对应函数。原有 `System`、`MaxSteps`、`MaxTokens` 和 `Metadata` 自动恢复，显式指定时必须一致。`History` 留空。流式输出只交付后续新片段。
- 直接运行用 `Agent.Resume`。托管会话用原 `Session.Resume`，或在新进程创建空 Session 后调用 `Session.Resume`。会话的既有轮次和 Run ID 会恢复。暂停期间旧轮次可读，同一会话发起新请求返回 `reins.ErrSessionPaused`。跨进程交接后只使用接手的会话，旧进程内的 Session 不会自动同步。参见[会话续接测试](../session_checkpoint_test.go)。
- 校验或领取前失败时不启动模型、工具或生命周期事件。内容损坏、错误决定、配置不符等可用 `errors.Is(err, reins.ErrInvalidCheckpoint)` 判断。缺失或已被领取的 ID 返回 `reins.ErrCheckpointUnavailable`。取消发生在领取前，可用新上下文再试。领取后取消按[中断规则](design.md#历史追加与中断)结束，未启动请求补上未执行结果。

## 存储与故障边界

**检查点包含原始消息、系统指令、工具参数与结果，即使没有开启 Trace 正文采集。** 参数按字节保存，保留不合法的 JSON 和空白。不能无损写入 JSON 的消息文本、调用标识或元数据会让保存失败。检查点不保存模型回调、客户端或 API 密钥配置，但敏感信息可能来自消息和工具本身。请限制存储访问、配置保留期限，按应用要求加密。检查点 ID 校验内容一致性，不能替代可信存储和审批人授权。

内置 [FileCheckpoints](../checkpoint_file.go) 面向支持硬链接的本地文件系统。新目录权限为 `0700`，文件为 `0600`，已存在目录的权限由调用方管理。先完整写入临时文件，再用硬链接原子发布。领取时创建同一文件的 `.claimed` 硬链接，只有一个进程能成功。原文件与领取标记供人工核查，保留期间不要单独删除标记或回滚目录。清理时先移除原文件，再移除标记，并确保没有在途请求或旧副本会被重新发布。

自定义 [CheckpointStore](../checkpoint.go) 需提供原子保存、只读加载和一次性领取。存储必须在所有执行者之间共享，ID 不可覆盖、不可复用。可用数据库唯一键和带状态条件的更新实现。保存失败不能发布可领取的记录。审批前保存失败会结束本次运行，未启动的剩余请求得到配对结果。成功发布后，即使回调随即取消，已发布的检查点仍有效。

**只能从已成功保存且未被领取的暂停点恢复。** 领取发生在继续执行之前。若进程在领取后、下次保存前崩溃，SDK 不会重新发放旧检查点。尤其在外部写入结果未知时，应先核对外部系统，结合业务幂等键或事务处理。单次领取不能保证任意外部系统恰好写入一次。流式回复中途、正在运行的工具和机器断电时的任意指令位置都不在恢复范围内。

## 事件与 Trace

`Resume` 中 `MaxTokens` 为零表示继承，非零且与原限额不同会在领取前被拒绝。已达限仍可等待审批，恢复后先处理待审工具。若没有下一次决策的预算，就不再创建步骤交接检查点。[恢复测试](../token_budget_test.go)覆盖限额冲突、用量缺失和下一轮追问。

同一逻辑 Run 延续原有 Run ID、Agent ID、步骤号、预算和用量。等待审批不会增加 Step 或 Attempt。保存成功后发出 `RunPaused`，领取成功后发出 `RunResumed` 并带上此前的暂停原因。已交付的 `ToolRequested`、`ModelFinished` 等事件不会重发，`RunFinished` 只在最终结束时发出。

Trace v1 新增非终态 `paused` 和可选的 `ToolCall.Approval`，值为 `pending`、`approved` 或 `rejected`。字段缺失表示未记录人工审批。人工决定和实际执行状态分别读取，批准后仍可能因取消或策略变化未执行。暂停时 Run 没有结束时间，汇总耗时为零。终态耗时包含等待时间。用终态 Trace 替换同一 Run 的临时记录，不能把各段累计用量相加或当成多个评测样本。
