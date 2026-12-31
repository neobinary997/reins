<h1 align="center"><img src="docs/assets/reins.png" width="96" height="96" alt="马头和缰绳组成的字母 R"><br>Reins</h1>

<p align="center"><strong>Run agents in Go. Trace each step. Catch regressions.</strong></p>
<p align="center"><a href="https://github.com/neobinary997/reins/releases/tag/v0.3.0">v0.3.0</a> · <a href="go.mod">核心 SDK Go 1.22+</a> · <a href="integrations/go.mod">可选集成 Go 1.26+</a> · <a href="LICENSE">Apache-2.0</a></p>

**Reins 是一个可嵌入 Go 应用的 Agent Harness SDK。** 你提供模型和工具，Reins 负责多轮调用、执行控制和会话历史。保存执行轨迹（Trace）和测试报告等证据后，你可以离线复查结果，逐个比较新版 Agent 在哪些任务上有改善，在哪些任务上出现了回归。

[运行示例](#运行示例) · [接入 Go](#在-go-应用里使用-reins) · [从运行到验收](#从运行到验收) · [OpenTelemetry 与 Langfuse](#opentelemetry-与-langfuse) · [设计取舍](#设计取舍) · [实验结果](#实验结果) · [文档](#文档与验证)

## 运行示例

**两份修复都通过了公开测试，哪一份破坏了兼容性？** 在仓库根目录运行 [Coding Agent 示例](examples/coding/README.md)。它使用预设模型，在两个独立的临时目录里执行真实 Go 测试，无需 API 密钥或 Docker。

```sh
go run ./examples/coding
```

两份修复都能把 `"Doe, Jane"` 解析成一个 CSV 字段。等 Agent 结束后，应用再加入[独立的兼容性测试](examples/coding/testdata/compat_test.go)，检查解析空行时能否像以前一样返回空切片且不报错。

| 修复 | 停止原因 | 公开测试 | 兼容性测试 |
| --- | --- | --- | --- |
| `compatible` 保留空行处理 | `completed` | 通过 | 通过 |
| `regression` 删除空行处理 | `completed` | 通过 | **失败** |

**`completed` 表示模型给出了最终答复。应用根据验收结果决定是否接受修复。** 看到 `expected regression detected` 且命令正常退出，说明示例成功检出了第二份修复的回归。

[保存归档并离线比较](examples/coding/README.md#离线比较两份实验) · [在 CI 中拦截回归](examples/coding/README.md#用退出码拦截回归) · [查看 Langfuse 对比截图](docs/integrations/evidence/csv.png)

## 在 Go 应用里使用 Reins

执行 Agent、离线评测和比较实验只需安装核心 SDK。它支持 Go 1.22+，仅依赖标准库。需要把结果导出到外部平台时，见[可选集成](#opentelemetry-与-langfuse)。

```sh
go get github.com/neobinary997/reins@v0.3.0
```

将模型和工具传给 `reins.New`，得到可复用的 Agent。通过 `ctx` 控制取消和超时。

```go
agent, err := reins.New(model, tool)
if err != nil {
	log.Fatal(err)
}
result, err := agent.Run(ctx, "怎么运行测试？")
if err != nil {
	log.Fatal(err)
}
fmt.Println(result.Output)
fmt.Println(result.Trace.StopReason, result.Trace.Summary().Steps)
```

<details>
<summary>展开完整示例，使用预设模型查询测试命令，无需密钥</summary>

在仓库外新建空目录，进入目录后执行 `go mod init example.com/reins-demo` 和上面的 `go get` 命令。将以下代码保存为 `main.go`，执行 `go run .`。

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
			call := reins.ToolCall{ID: "1", Name: "test_command", Arguments: json.RawMessage("{}")}
			return reins.Reply{Calls: []reins.ToolCall{call}, FinishReason: reins.FinishToolCalls}, nil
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
	ctx := context.Background()
	result, err := agent.Run(ctx, "怎么运行测试？")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Output)
	fmt.Println(result.Trace.StopReason, result.Trace.Summary().Steps)
}
```

程序先打印工具返回的 `go test ./...`，再打印 `completed 2`。模型用了两步，先请求工具，再读取结果作答。

</details>

`Run` 默认最多执行 20 步，工具按请求顺序串行执行。步数耗尽时 `err` 仍为 `nil`，请检查[停止原因](docs/execution.md#读取运行结果)。用 `RunWith` 可调整步数、检查工具权限或[等待人工审批](docs/checkpoints.md)。

### 流式输出

在仓库根目录运行 `go run ./examples/streaming`，看 Agent 分段显示书名、查询馆藏并回答书架位置。[图书查询测试](examples/streaming/main_test.go)展示了两种情况。答错书架时，评测判为失败。只展示预览、未采集答复时，评测判为证据不足。

接入真实模型时，可用[内置 OpenAI Chat Completions 适配器](docs/execution.md#openai-适配器)和 [`OnTextDelta`](docs/execution.md#流式输出) 接收流式预览，最终答复以 `result.Output` 为准。

## 从运行到验收

Reins 用 [Trace v1](docs/design.md#trace-v1) 连接执行与评测。应用负责独立验收和指定必选检查，可以单独引入 `eval` 读取已有记录，无需再次调用模型或工具。

```mermaid
flowchart TD
    A["应用提供模型和工具"] --> B["Agent.Run / RunWith"]
    B --> C["答复与新增消息"]
    B --> D["Trace v1"] --> F["eval.Evaluate"]
    E["独立测试报告等证据"] --> F
    F --> G["按用例将报告汇成两组实验"] --> H["eval.Compare 逐项定位回归"]
```

以开头的 CSV 修复为例，应用要求 `TestCSV` 和 `TestCompatibility` 都通过。[逐例比较示例](eval/compare_example_test.go)用两份固定报告展示了如何通过用例 ID、运行 ID 和检查名定位回归。

```text
passed 1/1 -> 0/1
csv regressed run-a run-b
TestCompatibility pass fail
```

换验收规则时，可以用已有证据重新评测。换模型或提示词时，需要重新运行任务。[`batch`](docs/batch.md) 支持按样本准备和清理环境、有限并发与多轮比较。效率指标只纳入双方都通过且该项数据完整的配对。

## OpenTelemetry 与 Langfuse

可选的 `integrations` 模块需要 Go 1.26+。在应用项目中运行以下命令，将两个模块都安装到 v0.3.0。

```sh
go get github.com/neobinary997/reins@v0.3.0 github.com/neobinary997/reins/integrations@v0.3.0
```

| 用途 | 调用方式 | 示例与指南 |
| --- | --- | --- |
| 接入 OpenTelemetry Collector | 用 `otel.Exporter.Export` 通过 OTLP/HTTP 发送终态 Trace | [接入与本地验收](docs/integrations/opentelemetry.md) |
| 在 Langfuse 查看调用树 | 用 `ExportTrace` 上传一次独立运行 | [4 次模型调用、5 次请求尝试](docs/integrations/evidence/tree.png) |
| 对比两个版本的回归 | 用 `ExportBatch` 按轮创建 Langfuse 实验，按用例配对 | [复现 CSV 对比](docs/integrations/langfuse.md#本机复现) |
| 补传评分 | 用 `ExportReport` 发送已有报告的评分，无需重新执行 Agent | [补分与版本规则](docs/integrations/langfuse.md#应用调用) |

只有应用显式调用导出器才会发送数据。默认不上传模型正文、工具参数与结果、评测证据或判定理由。首次向 Langfuse 上传时，按用途选择 `ExportTrace` 或 `ExportBatch`。同一个 Run 后续只补分，避免重复观测。

## 设计取舍

**为什么 4 步有 5 次请求尝试？** CSV 示例模拟首次请求超时后重试成功。一次模型决策及其工具调用算一个 Step，适配器报告的每次请求各记一个 Attempt。内核与内置 OpenAI 适配器均不自动重试。[尝试记录](internal/loop/attempt.go) · [重试与离线重评测试](internal/loop/attempt_test.go)

**写入途中取消，下一轮会看到什么？** 已确认的结果保留。尚未启动的调用记为 `not_executed`，已启动但无法确认结果的调用记为 `outcome_unknown`。续接会话时不会自动重放历史写入。[工具调度](internal/loop/tool.go) · [中断后追问测试](session_interrupt_test.go)

**两个进程同时批准同一请求会怎样？** 内置文件存储通过硬链接原子领取检查点，只有一个进程能继续。若进程在领取后崩溃，应用仍需核对外部写入。[文件存储](checkpoint_file.go) · [双进程竞争测试](checkpoint_process_test.go)

## 实验结果

**只取回旧文件的一部分，整次任务就更省 Token 吗？** 在两个 DeepSeek 版本和一个 Qwen 版本上，我们测试了六种上下文策略。其中两种都在改写文件后把旧内容换成引用。需要旧版时，一种取回全文，另一种按关键词或行号取回。

| 任务 | 局部恢复的表现 | 相对取回全文的输入变化 |
| --- | --- | --- |
| 对照改写前后的示例 | 12 次都只取回目标行，全部答对 | **减少 28.33%～38.45%** |
| 修复 CSV | 12 次中有 8 次累计取回量达到或超过原文件大小 | **增加 8.33%～31.04%** |

查找线索明确时，关键词能定位到一行。普通修复中，大范围读取和重复请求可能抵消收益。表中范围来自三个模型版本各自的[配对统计](docs/batch.md#跨轮统计比较)。[实验](docs/context-compression.md)只允许改写一个文件，并加入了 8 KiB 填充注释。[裁剪策略](examples/coding/context_test.go)仅用于实验，SDK 默认保留完整历史。[查看逐次数据](docs/testdata/context-runs-v5.csv)

在另一组[历史缺陷任务](benchmarks/coding/README.md#首次真实模型基线)中，DeepSeek 单轮生成的三份修复都通过了公开测试和独立验收。但基准还要求 Agent 正常结束，其中一题耗尽了步数，最终只有 **2/3** 的任务通过。

## 文档与验证

- **安装与升级**　[v0.3.0 发布说明](docs/releases/v0.3.0.md) · [使用本地源码](docs/releases/v0.2.0.md#使用源码) · [更新日志](CHANGELOG.md)
- **接入应用**　[自定义模型与工具](docs/execution.md#接入自定义模型和工具) · [会话与历史](docs/execution.md#会话与历史快照) · [审批与跨进程恢复](docs/checkpoints.md)
- **验证结果**　[离线评测](docs/evaluation.md) · [实验比较](docs/experiments.md) · [批量执行](docs/batch.md) · [示例性能实测](docs/performance-results.md)
- **了解实现**　[架构原则](docs/principles.md) · [包与目录](docs/design.md#包与目录) · [开发指南](docs/development.md) · [兼容性约定](docs/execution.md#兼容性)

文件工具、Docker 隔离和验收规则由应用提供。Trace [默认省略正文](docs/execution.md#保存证据)，[检查点](docs/checkpoints.md#存储与故障边界)包含原始上下文，请限制存储访问。

在仓库根目录运行 `go test ./...` 测试核心 SDK，运行 `bash scripts/check-offline.sh` 复验 [CI 回归检查](.github/workflows/offline.yml)。两者均可离线执行。根目录测试不进入嵌套模块，见[单独验证集成模块](docs/development.md#验证集成模块)。

## Roadmap

[v0.4.0 开发计划](docs/v0.4.0-plan.md)聚焦上下文管理、单次运行的 Token 预算、重复与无进展检测。开发分支已离线验证[评测基线](benchmarks/coding/baselines/v04-long-log/README.md)、[单次运行的 Token 预算](docs/execution.md#统计尝试与用量)、[可选请求窗口](docs/execution.md#可选的请求窗口)、[按会话取回原文的示例](examples/coding/README.md#按会话取回旧版)和[重复检测与单步提示](docs/repetition.md)。[Reins 组合场景](examples/coding/README.md#预算窗口和重复提示的组合验证)已通过本机和 Docker 验收。[与 v0.3.0 的离线对照](benchmarks/coding/baselines/v04-matrix/README.md)已跑完五组配置，预设模型和本机模拟服务共 50 次运行全部通过。Spur 独立复验和真实任务收益仍待验证。

[v0.3.0](docs/releases/v0.3.0.md)已离线验证会话恢复、审批期间取消、拒绝理由、结构体工具、有限并行、工具进度、运行中插话和逐步准备消息。[版本计划与验收](docs/v0.3.0-plan.md)记录了具体范围。独立编程助手 [Spur](https://github.com/neobinary997/spur) 已在独立仓库使用公开候选版完成 M5.3 本地集成验收，覆盖终端、工作区和本地存储。[查看 SDK 调研与设计依据](docs/agent-sdk-landscape.md)。

后续再单独比较模型和提示词。现有的[单题试跑](benchmarks/coding/efficiency.md#qwen-单题试跑)仅供探索。

Reins 意为“缰绳”。[标志](docs/assets/reins.png)用马头和缰绳勾出字母 R。项目采用 [Apache License 2.0](LICENSE)。
