<h1 align="center"><img src="docs/assets/reins.png" width="128" height="128" alt="马头和缰绳组成的字母 R"><br>Reins</h1>

<p align="center"><strong>Run agents in Go. Trace each step. Catch regressions.</strong></p>

<p align="center">
  <a href="docs/principles.md">架构原则</a> ·
  <a href="docs/design.md">核心设计</a> ·
  <a href="docs/design.md#trace-v1">Trace 契约</a> ·
  <a href="#评测示例">评测示例</a> ·
  <a href="#roadmap">Roadmap</a>
</p>

**Reins 是一个可嵌入 Go 应用的轻量级 Agent Harness SDK。** 你可以使用随 SDK 提供的 OpenAI 适配器或接入自己的模型。注册工具后，Reins 负责执行循环并记录每一步。更换模型、调整提示词或修改工具后，用同一组任务就能检查哪些表现改善了、哪些出现了回归。

> **项目状态**　多轮执行、执行控制、Trace v1、内存会话和单次运行的离线评测已通过测试。预设模型已通过 [Coding Agent 端到端验收](#运行-coding-agent-验收)。SDK 尚未发布。首版范围见[验收标准](docs/design.md#第一阶段验收标准)。

## 运行最小示例

在仓库根目录运行[包外示例](example_test.go)，无需模型账号或 API 密钥。

```sh
go test -run '^Example$' -count=1 -v .
```

预设模型第一轮请求 `read_file`，工具从内存读取示例 README。第二轮模型根据工具结果回答如何运行测试。示例会校验最终答复和 Trace 中的两个步骤。

`reins.New(model, tools...)` 创建可复用的 Agent。`agent.Run(ctx, input)` 默认最多执行 20 步，工具按请求顺序执行。运行结束后，从 `result.Trace.StopReason` 查看停止原因，从 `result.Trace.Summary()` 查看调用次数、耗时和用量完整性。消息包含正文，默认 Trace 只记录执行事实。

## 接入 OpenAI

使用 `github.com/neobinary997/reins/providers/openai` 包创建模型。下面的函数从应用环境读取配置，调用 `agent.Run` 时才会发送请求。

```go
func newAgent() (*reins.Agent, error) {
    model, err := openai.New(openai.Config{
        APIKey: os.Getenv("OPENAI_API_KEY"),
        Model:  os.Getenv("OPENAI_MODEL"),
    })
    if err != nil {
        return nil, err
    }
    return reins.New(model)
}
```

默认使用 OpenAI Chat Completions。兼容端点可设置 `Config.BaseURL`。参见[配置与支持范围](docs/execution.md#openai-适配器)和[离线 HTTP 示例](providers/openai/example_test.go)。

```sh
go test -run '^ExampleNew$' -count=1 -v ./providers/openai
```

## 控制一次运行

用 `agent.RunWith(ctx, input, opts)` 单独配置本次运行。[执行控制示例](run_example_test.go)限制最多两步，拒绝写入并观察工具事件。模型收到拒绝结果后正常答复，Trace 显示请求了一次工具，实际启动了零次。

```sh
go test -run '^ExampleAgent_RunWith$' -count=1 -v .
```

可用选项、请求尝试的统计口径和正文采集边界见[执行控制与 Trace 接入](docs/execution.md)。

## 续接对话

用 `session := agent.NewSession()` 创建内存会话，之后每次调用 `session.Run(ctx, input)` 只传新输入。[会话示例](session_example_test.go)让模型在第二次运行时从历史中找出第一轮的兼容性要求。

```sh
go test -run '^ExampleAgent_NewSession$' -count=1 -v .
```

每次运行都有独立的 Trace。应用也可以自行保管历史，见[会话与历史快照](docs/execution.md#会话与历史快照)。

## 离线评测一次运行

用 `eval.Evaluate(ctx, input, checks...)` 对已有 Trace 追加检查。[可运行示例](eval/example_test.go)使用固定记录和合成的兼容性报告，不需要创建 Agent。

```sh
go test -run '^ExampleEvaluate$' -count=1 -v ./eval
```

这次 Run 正常结束，但兼容性测试失败。模型输入未采集，无法判断是否保留了系统指令。输入用量为 12 个 Token，符合 20 个 Token 的预算。如何编写检查和处理错误见[离线评测指南](docs/evaluation.md)。

## 运行 Coding Agent 验收

```sh
go run ./examples/coding
```

[示例应用](examples/coding/README.md)在两个独立的临时 Go 项目中修复同一个 CSV 缺陷。两次运行都能通过公开测试，第二次修复却破坏了空行处理。应用在运行结束后加入兼容性测试，分别得到 `pass` 和 `fail`。这个失败是刻意保留的对照。默认离线运行，无需密钥。也可[用百炼上的 DeepSeek 实跑](examples/coding/README.md#用百炼上的-deepseek-实跑)。

## 在 Go 应用里使用 Reins（目标用法）

把现有的 Go 函数注册为工具，选定模型，写下任务指令。同一份 Agent 定义可以用在两个地方。

- **在应用中**，传入用户请求，订阅模型和工具调用事件，按需取消执行。运行结束时，应用拿到最终输出、停止原因和资源用量。
- **在测试中**，为每个用例准备输入、初始环境和验收条件。修改 Agent 后重跑用例，逐条对比结果、执行过程和成本。

两者共用相同的执行逻辑。一次线上失败可以成为下一条回归用例，评测中失败的任务也可以像线上请求一样逐步排查。

## 从一次运行到一次评测

### Loop · 执行任务

一次运行（Run）可以包含多轮模型调用。每一轮，Reins 构建上下文并调用模型。如果模型请求使用工具，Reins 执行相应的工具，将结果带入下一轮。模型给出最终答复、预算耗尽、用户取消或发生无法恢复的错误时，运行结束。

Loop 记录**运行为什么结束**，评测器判断**任务是否成功**。即使模型正常回复“已修复”，评测器仍然可以根据失败的测试判定任务未完成。

### Trace · 还原执行过程

每次运行都会产生一条按步骤组织的执行轨迹（Trace）。它是 Loop 和 Eval 共用的数据契约，记录模型调用、工具执行、错误、耗时和可获取的 Token 用量。默认不保存消息正文、工具参数和返回内容，应用可以按需开启采集和脱敏。

开启模型输入采集后，可以对照会话历史和每轮交给 `Model.Generate` 的请求，检查其中是否包含关键指令。若模型包装层随后裁剪消息，Trace 不会自动记录裁剪结果。详见[模型输入的采集边界](docs/execution.md#模型输入的采集边界)。

### Eval · 验证改动

在 Reins 中，评测与执行同等重要。你可以单独使用执行循环，也可以用 Go 编写评测器，结合最终输出、任务结束后的环境状态和执行轨迹，从三个维度判断表现。

| 维度 | 要回答的问题 | 验收示例 |
| --- | --- | --- |
| 结果 | 任务完成了吗？ | 修复后，原有测试和新增的回归测试均通过 |
| 过程 | 执行时遵守约束了吗？ | 只修改了允许写入的文件 |
| 效率 | 完成任务消耗了多少资源？ | 统计耗时、Token 用量和工具调用次数 |

对于结果有波动的任务，同一用例可以重复运行，比较不同版本的成功率和资源消耗分布。

## 评测示例

**上下文压缩让输入 Token 减少了 35%，两版 Agent 都通过了 18 个任务。可以放心上线吗？**

以下为模拟数据。假设应用自行组织两组实验，均开启模型输入采集。实验组在模型包装层压缩上下文，并另存压缩后转发的请求。两组都从相同的仓库快照开始，使用相同的模型、工具、预算和验收测试，完成 20 个缺陷修复任务。

| 指标 | 基线版本 | 启用压缩 |
| --- | ---: | ---: |
| 通过任务数 | 18 / 20 | 18 / 20 |
| 每个任务平均输入 Token 数 | 40,000 | 26,000 |
| 每个任务平均耗时 | 52 秒 | 44 秒 |

逐个对比用例，可以看到总数掩盖了一次改善和一次回归。

| 任务 | 基线版本 | 启用压缩 |
| --- | --- | --- |
| 修复 JSON 字符转义 | 失败 | 通过 |
| 修复 CSV 解析并保持旧接口兼容 | 通过 | 失败 |

对照第二个任务的 Trace 和应用保存的请求，发现第 4 轮交给包装层的消息仍包含“保持旧接口兼容”，压缩后的请求却丢失了这条要求。第 5 轮，Agent 修改了公开函数的签名，兼容性测试随之失败。

有了这个线索，你可以调整压缩策略，让它始终保留用户约束。先重跑这条用例验证修复，再跑完整任务集，检查收益能否保留。

## 内核与扩展

当前 SDK 提供执行循环、内存会话、事件和单次运行的离线评测。应用通过模型、工具和运行选项配置行为。

| Reins 提供 | 应用可以自行决定 |
| --- | --- |
| 模型调用与工具调度 | 接入哪个模型、开放哪些工具、执行前如何审批 |
| 每轮合并已有历史和本次新增消息 | 设置系统指令，使用 Session 或在直接调用时提供历史 |
| 事件流与执行轨迹 | 哪些数据需要脱敏、如何存储、在哪里展示 |
| 对单份 Trace 运行多项检查 | 如何准备环境、提供外部证据、判定任务成功 |

在 Coding Agent 中，仓库操作、命令沙箱和测试环境都由应用提供。换成客服或数据分析 Agent 时，开发者可以替换工具、任务集和评测器，沿用相同的内核。

## 名字与标志

Reins 意为“缰绳”。标志用马头的轮廓勾出字母 **R**，青绿色的缰绳绕回字母中间，呼应 Agent 的执行循环。开发者可以决定每一步允许调用哪些工具、何时停下，以及怎样判断任务是否完成。

[查看透明底标志](docs/assets/reins.png)

## Roadmap

### 01 · 跑通一个可评测的任务

- [x] 用 Go 接入预设模型和工具，完成多轮运行，支持上下文取消和默认 20 步上限。
- [x] 支持配置步数上限和工具执行前检查。
- [x] 为每轮模型调用和工具执行生成结构化事件，记录运行的停止原因。
- [x] 用内存会话续接多轮对话，支持同一会话串行执行和排队取消。
- [x] 离线评测单次运行，独立报告通过、失败、证据不足和评测器错误。
- [x] 用第一个 Coding Agent 修复一个可复现的缺陷，通过自动化测试判定结果，并能从失败用例查看执行轨迹。

### 02 · 比较两版 Agent

- [ ] 支持批量用例、环境重置和重复运行，分别评测结果、过程与效率。
- [ ] 支持替换模型、提示词和上下文策略，对比基线与候选版本。
- [ ] 输出逐用例的改善与回归清单，关联对应的 Trace 和资源消耗。

### 03 · 接入真实应用与持续集成

- [ ] 支持流式交互、工具审批和运行状态的保存与恢复。
- [ ] 将评测接入 CI，让开发者按自己的验收规则拦截回归。
- [ ] 用一个非编程场景验证通用性，确保更换领域时无需修改内核。
