<h1 align="center"><img src="docs/assets/reins.png" width="128" height="128" alt="马头和缰绳组成的字母 R"><br>Reins</h1>

<p align="center"><strong>Run agents in Go. Trace each step. Catch regressions.</strong></p>

<p align="center">
  <a href="#运行-coding-agent-验收">运行示例</a> ·
  <a href="#在-go-应用里使用-reins">接入 Go 应用</a> ·
  <a href="docs/execution.md">执行与 Trace</a> ·
  <a href="docs/evaluation.md">离线评测</a> ·
  <a href="#内核与扩展">包与示例</a> ·
  <a href="#roadmap">Roadmap</a>
</p>

**Reins 是一个可嵌入 Go 应用的轻量级 Agent Harness SDK。** 你提供模型和工具，Reins 负责多轮调用、执行控制和会话历史。每次运行都会生成一份执行轨迹（Trace）。你可以结合测试报告等外部证据，反复评测同一份记录，无需再次调用模型或工具。

> **Reins v0.1.0** · [安装与接入](#在-go-应用里使用-reins) · [首版发布说明](docs/releases/v0.1.0.md) · [更新日志](CHANGELOG.md) · [兼容性约定](docs/execution.md#兼容性)

## 运行 Coding Agent 验收

在仓库根目录用 Go 1.22 或更高版本运行。默认使用预设模型，在临时目录执行真实的 Go 测试，无需 API 密钥或 Docker。

```sh
go run ./examples/coding
```

[示例应用](examples/coding/README.md)在两个独立的项目副本中修复同一个 CSV 解析缺陷。两种修复都能正确处理引号内的逗号，也都通过了公开测试。等 Agent 结束后，应用再加入独立的兼容性测试。

| 预设修复 | 运行停止原因 | 公开测试 `TestCSV` | 兼容性测试 `TestCompatibility` |
| --- | --- | --- | --- |
| `compatible` 保留空行处理 | `completed` | `pass` | `pass` |
| `regression` 删掉空行处理 | `completed` | `pass` | `fail` |

**`completed` 表示模型给出了最终答复。任务是否成功，要看验收结果。** 命令打印 `expected regression detected` 并正常退出，说明它检出了预设的回归。

两组都会显示 `steps=4 attempts=5 tools=4`。预设模型模拟了首次请求超时后重试成功，重试增加一次请求尝试（Attempt），仍属于同一个步骤（Step）。

加上 `-out` 可以[保存归档并离线比较](examples/coding/README.md#离线比较两份实验)。归档包含示例源码和测试报告。另可[通过百炼调用 DeepSeek](examples/coding/README.md#用百炼上的-deepseek-实跑)，该模式需要 Docker 和密钥，会产生模型费用。

## 在 Go 应用里使用 Reins

需要 Go 1.22 或更高版本。[Reins 模块](go.mod)只依赖 Go 标准库。在仓库外新建一个空目录，进入目录后初始化示例模块。已有 Go 模块可跳过这一步。

```sh
go mod init example.com/reins-demo
```

在项目目录中直接安装 Reins。

```sh
go get github.com/neobinary997/reins
```

要指定版本，可运行 `go get github.com/neobinary997/reins@v0.1.0`。已设置本地 `replace` 的项目请按[迁移步骤](docs/releases/v0.1.0.md#从本地源码切换到发布版本)移除替换。

**从本地源码试用**。若要直接使用本地工作区，可跳过上面的安装命令，将 `/path/to/reins` 换成本仓库的绝对路径。`v0.0.0` 只作本地占位。

```sh
go mod edit -require=github.com/neobinary997/reins@v0.0.0 \
  -replace=github.com/neobinary997/reins="/path/to/reins"
```

### 运行最小示例

下面的程序可以离线运行。第一步，预设模型请求工具查询项目的测试命令。第二步，模型读取工具结果并答复。把代码保存到调用方模块的 `main.go` 后运行 `go run .`。

```go
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	"github.com/neobinary997/reins"
)

func main() {
	model := reins.Model{
		Name: "scripted",
		Generate: func(_ context.Context, req reins.Request) (reins.Reply, error) {
			last := req.Messages[len(req.Messages)-1]
			if last.Result != nil {
				return reins.Reply{Text: last.Result.Content, FinishReason: reins.FinishStop}, nil
			}
			return reins.Reply{
				FinishReason: reins.FinishToolCalls,
				Calls: []reins.ToolCall{{
					ID: "1", Name: "test_command", Arguments: json.RawMessage("{}"),
				}},
			}, nil
		},
	}
	tool := reins.Tool{
		Definition: reins.ToolDefinition{Name: "test_command"},
		Execute: func(context.Context, json.RawMessage) (string, error) {
			return "go test ./...", nil
		},
	}

	agent, err := reins.New(model, tool)
	if err != nil {
		log.Fatal(err)
	}
	result, err := agent.Run(context.Background(), "怎么运行测试？")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Output)
	fmt.Println(result.Trace.StopReason, result.Trace.Summary().Steps)
}
```

```text
go test ./...
completed 2
```

`reins.New(model, tools...)` 创建可复用的 Agent。`Run` 默认最多执行 20 步，每步按请求顺序串行处理工具。如果最后一步完成了工具调用，仍未取得最终答复，`err` 为 `nil`，`result.Trace.StopReason` 为 `trace.StepLimit`。参见[全部停止原因](docs/execution.md#读取运行结果)。

### 接入 OpenAI

在上面的程序中导入 `os` 和 `github.com/neobinary997/reins/providers/openai`，将 `model := reins.Model{...}` 替换为下面的代码。应用从环境变量读取配置，调用 `Run` 时才会发送真实请求，可能产生费用。

```go
model, err := openai.New(openai.Config{
	APIKey: os.Getenv("OPENAI_API_KEY"),
	Model:  os.Getenv("OPENAI_MODEL"),
})
if err != nil {
	log.Fatal(err)
}
```

内置适配器支持 Chat Completions 文本和函数工具调用。兼容端点可设置 `Config.BaseURL`。适配器不自动重试，建议通过 `context.WithTimeout` 限制整次运行。详见[配置与支持范围](docs/execution.md#openai-适配器)和[自定义模型与工具](docs/execution.md#接入自定义模型和工具)。

### 流式输出

在仓库根目录运行[图书查询示例](examples/streaming/main.go)即可离线体验。预设模型先分段说明要查的书名，再调用馆藏工具，最后根据查询结果分段作答。示例刻意放慢了片段显示速度，按 Ctrl+C 可以中断。

```sh
go run ./examples/streaming
```

```text
我来查一下《星图手册》的馆藏位置。
找到了，请到二楼 A-17 书架取书。
completed · 2 步 · 1 次查询
```

在[最小示例](#运行最小示例)中，将调用 `agent.Run` 到打印结果的几行换成下面的代码。设置 `OnTextDelta` 后，OpenAI 适配器会边接收边交付文本。普通 `Run` 仍一次返回完整结果。

```go
result, err := agent.RunWith(context.Background(), "怎么运行测试？", reins.RunOptions{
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

工具调用前的说明也会显示。界面可按 `d.StepID` 分开显示各步预览，运行结束后以 `result.Output` 为准。每个片段可能包含多个 Token。参见[流式输出与中断处理](docs/execution.md#流式输出)和[离线示例](run_example_test.go)。

## 从一次运行到一次评测

### 控制一次运行

通过 `agent.RunWith(ctx, input, opts)` 为本次运行设置系统指令、步数上限和回调。[执行控制示例](run_example_test.go)用 `CheckTool` 拒绝写入，用 `Observe` 观察事件。模型收到拒绝结果后正常答复。此时 `result.Trace.Summary()` 中 `ToolCalls` 为 1，`ToolsStarted` 为 0。

Trace v1 记录调用状态、错误类别、耗时和可获取的 Token 用量。[最小示例](#运行最小示例)中的模型没有报告请求尝试，因此 `result.Usage.InputComplete` 为 `false`，无法据此认定输入用量为零。

消息正文、工具参数、工具结果和错误原文默认不写入 Trace。启用 `Capture` 后可选择保留或脱敏。模型输入快照只覆盖交给 `Model.Generate` 的请求，详见[采集边界](docs/execution.md#模型输入的采集边界)。

### 续接对话

用 `session := agent.NewSession()` 创建内存会话。每次 `session.Run(ctx, input)` 只传新输入。同一会话串行执行，每次运行有独立的 Trace。会话保存完整消息，应用负责保存 Trace。

自行管理历史时，直接调用 `agent.RunWith`，通过 `RunOptions.History` 提供历史，每次只追加 `result.Messages`。中断后，已接收的工具请求仍与结果配对，续接时不会自动重放。详见[会话与历史快照](docs/execution.md#会话与历史快照)。

### 等待人工审批与跨进程恢复

在 `RunOptions.Checkpoints` 配置私有存储。工具需要人工审批时，`CheckTool` 返回 `false, reins.ErrApprovalRequired`。保存成功后，应用记下 `result.Pause.ID` 就可以退出。另一个进程用 `reins.InspectCheckpoint` 查看请求，再用 `agent.Resume` 或 `session.Resume` 批准或拒绝这一条。设置 `PauseAfterStep` 也可以在完成一批工具且还有下一步预算时主动暂停。

**暂停时 `err` 为 `nil`，`result.Messages` 为空。** 每次调用或恢复后都要检查 `result.Pause`。整次运行结束后再追加自管历史、[评测最终记录](docs/evaluation.md#准备输入)。[批量执行](docs/batch.md#暂停与批量执行)会拒绝暂停快照，应用需在 `Environment.Run` 内完成恢复。

检查点包含原始正文，同一个 ID 只能领取一次。仅支持从保存成功的暂停点继续。参见[分进程体验批准和拒绝](docs/checkpoints.md#分进程体验)、[Go 接入示例](checkpoint_example_test.go)和[跨进程竞争测试](checkpoint_process_test.go)。

### 离线评测一次运行

用 `input := eval.Input{Trace: result.Trace}` 准备输入，调用 `eval.Evaluate(ctx, input, checks...)`。也可以从 JSON 读回已有记录，单独使用 `eval` 包。内置的 `eval.InputTokenLimit` 检查输入预算，`eval.OutputEquals` 比较完整保留的内嵌答复。应用可以编写 Go 函数检查外部报告。

[离线评测示例](eval/example_test.go)用一份固定记录和一份合成报告，得到三项独立结论。

| 检查 | 结论 | 依据 |
| --- | --- | --- |
| `compatibility` | `fail` | 兼容性测试报告显示失败 |
| `instruction` | `insufficient_evidence` | 未采集模型输入，无法核对系统指令 |
| `input_token_limit` | `pass` | 输入用量为 12 个 Token，预算为 20 个 Token |

检查本身出错时，错误会单独列入 `Report.Errors`，其余检查仍可继续。应用根据 `Report.Results` 和 `Report.Errors` 决定整体是否达标。参见[离线评测指南](docs/evaluation.md)。

## 内核与扩展

| 包 | 已实现的职责 | 示例 |
| --- | --- | --- |
| [`reins`](agent.go) | 定义 Agent、注册工具、配置运行，管理内存会话和检查点 | [执行控制](run_example_test.go) · [会话](session_example_test.go) · [自管历史](history_codec_example_test.go) · [审批与恢复](examples/approval) |
| [`internal/loop`](internal/loop) | 推进步骤、校验回复、调度工具、配对结果 | [两步工具调用](example_test.go) |
| [`model`](model) | 定义模型请求、回复、消息和工具协议 | [预设模型](examples/coding/scripted.go) |
| [`providers/openai`](providers/openai) | 适配 OpenAI Chat Completions | [本地 HTTP 示例](providers/openai/example_test.go) |
| [`trace`](trace) | 定义事件和 Trace v1，提供快照与用量汇总 | [重试与离线汇总](internal/loop/attempt_test.go) |
| [`eval`](eval) | 用 Trace 和外部证据评测一次运行，比较两组实验报告 | [离线评测](eval/example_test.go) · [逐例比较](eval/compare_example_test.go) |
| [`batch`](batch) | 管理样本环境和并发执行，生成每轮实验，归档并比较两版批次 | [运行与比较](batch/example_test.go) · [环境重置](docs/batch.md#环境如何重置) |

文件读写、测试命令、Docker 隔离和 CSV 验收规则都在 [Coding Agent 示例](examples/coding)中。[图书查询测试](examples/streaming/main_test.go)沿用相同的执行循环，通过 `eval.OutputEquals` 核对馆藏位置。查错书架时运行正常完成，评测判为失败。仅开启流式预览、未采集最终答复时，该检查返回证据不足。

## 开发与验证

在本仓库根目录运行以下命令。示例和默认测试均可离线执行，OpenAI 示例使用本地 HTTP 服务。

```sh
go test -count=1 -run '^Example' -v . ./providers/openai ./eval ./batch
go test ./...
go vet ./...
GOFLAGS=-race go test ./...
bash scripts/check-offline.sh
```

[离线回归检查](examples/coding/README.md#在-ci-中运行离线检查)把当前 CSV 修复与已通过验收的固定基线比较，再用已知回归验证拦截是否生效。无需模型密钥或 Docker。

[Coding Agent 历史缺陷任务](benchmarks/coding/README.md)从三个真实修复提交提取问题。保留对应 Git 历史即可复验每题的独立验收。用 [`codingbench`](benchmarks/coding/README.md#运行和归档实验) 在 Docker 中跑两批预设修复，保存实验配置和逐题报告，再离线比较哪些用例在公开测试通过后仍有回归。

[首次真实模型基线](benchmarks/coding/README.md#首次真实模型基线)使用百炼上的 `deepseek-v4.1-flash-1017`。一轮三题均通过公开测试和独立验收，其中一题耗尽步数，最终任务通过 2/3。归档可离线读取，无需密钥。

[架构原则](docs/principles.md) · [核心设计](docs/design.md) · [Trace v1](docs/design.md#trace-v1) · [开发指南](docs/development.md) · [性能审查](docs/performance-review.md) · [示例性能实测](docs/performance-results.md)

## Roadmap

### 01 · 跑通一个可评测的任务

- [x] 通过自定义模型或 OpenAI Chat Completions 适配器执行多轮工具调用。
- [x] 支持步数限制、上下文取消、同步工具检查和执行事件。
- [x] 用 Trace v1 记录步骤、请求尝试和工具结果状态，支持按需采集正文和汇总用量。
- [x] 用内存会话续接对话，支持同一会话串行执行和排队取消。
- [x] 离线评测单次运行，区分通过、失败、证据不足和评测器错误。
- [x] 用预设模型和真实 Go 测试验证 CSV 修复，检出兼容性回归并从归档重新评测。

### 02 · 比较两版 Agent

已有两组评测报告时，用 [`eval.Compare`](docs/experiments.md) 按用例 ID 配对，按检查名定位回归。效率均值只纳入两版都通过且该指标数据完整的用例。运行 [CSV 离线比较](examples/coding/README.md#离线比较两份实验)可以看到 `TestCompatibility` 从通过变为失败。

- [x] 支持[批量执行和环境重置](docs/batch.md)，从完整用例计划和已有报告生成 `eval.Experiment`。
- [x] 支持[重复运行](docs/batch.md#重复运行)，默认一轮，`Repeats` 指定总轮数。按样本重建环境，按轮次导出实验。
- [x] 支持[有限并发](docs/batch.md#有限并发)，默认串行，`Parallelism` 限制同一轮从准备到清理同时占用的环境数。
- [x] 支持[跨轮统计比较](docs/batch.md#跨轮统计比较)，查看配对通过率、覆盖数、逐轮检查和资源消耗。
- [x] 在同一任务集上[对比完整保留、按批次裁剪、改写后裁剪、两种全文恢复提示和局部恢复](docs/context-compression.md)，核对修复质量、重读开销和旧版恢复成本。
- [ ] 在同一任务集上分别对比模型和提示词。
- [x] 输出逐用例的改善与回归清单，关联对应的 Trace 和资源消耗。

<details>
<summary>评测示例（模拟数据） · 两版都通过 18 个任务，为什么还要逐个比较？</summary>

假设应用自行组织两组实验，固定项目快照、模型、工具、预算和验收测试。实验组在模型包装层压缩上下文。两组都采集模型输入，实验组另存压缩后转发的请求。

| 指标 | 基线版本 | 启用压缩 |
| --- | ---: | ---: |
| 通过任务数 | 18 / 20 | 18 / 20 |
| 每个任务平均输入 Token 数 | 40,000 | 26,000 |
| 每个任务平均耗时 | 52 秒 | 44 秒 |

平均输入 Token 数减少了 35%，通过总数相同。逐个对比用例，才能看到一次改善和一次回归。

| 任务 | 基线版本 | 启用压缩 |
| --- | --- | --- |
| 修复 JSON 字符转义 | 失败 | 通过 |
| 修复 CSV 解析并保持旧接口兼容 | 通过 | 失败 |

对照第二个任务的 Trace 和应用保存的请求，发现第 4 轮交给包装层的消息仍包含“保持旧接口兼容”，压缩后的请求却丢失了这条要求。第 5 轮，Agent 修改了公开函数的签名，兼容性测试随之失败。

</details>

### 03 · 接入真实应用与持续集成

- [x] 支持[文本流式输出](#流式输出)，可按步骤显示模型回复并随时取消运行。
- [x] 支持[长时间人工审批和跨进程恢复](docs/checkpoints.md)，可从工具审批点或完整步骤边界继续。
- [x] 提供[离线 CI 回归检查](.github/workflows/offline.yml)，按应用指定的[必选检查](examples/coding/README.md#用退出码拦截回归)拦截回归和无法判定的结果。
- [x] 用[图书查询](examples/streaming)验证非编程场景，沿用内核完成工具调用、流式展示和离线评测。

## 名字与标志

Reins 意为“缰绳”。[标志](docs/assets/reins.png)用马头的轮廓勾出字母 **R**，青绿色的缰绳绕回字母中间，呼应 Agent 的执行循环。

## 许可证

Reins 采用 [Apache License 2.0](LICENSE)（`Apache-2.0`）。
