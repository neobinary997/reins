# Reins 首页内容方案

基于 `v0.1.0` 的公开 API 和 `b9bbbe6` 的[仓库首页](../README.md)。建议用下面的问题串起演示、设计和实测。

**Agent 给出了答案，应用怎么知道任务真的完成了？**

第一次接入的 Go 开发者应能直接找到安装命令、可运行的示例和接入边界。想了解实现的读者可以从同一个例子追到执行循环、失败处理、验收测试和实验数据。两条阅读路径共用一份事实，首页不另设个人介绍或技术栈清单。

## 首屏文案草案

保留现有标志和英文短句。压缩标题区，让读者在第一个代码块之前看到用途和运行条件。

> **Reins**
>
> Run agents in Go. Trace each step. Catch regressions.
>
> Reins 是一个可嵌入 Go 应用的 Agent Harness SDK。你提供模型和工具，Reins 负责多轮调用、执行控制和会话历史。把每次运行的执行轨迹（Trace）和测试报告等证据一起保存，就能离线复查结果，逐个比较两个版本在哪些任务上有改善或回归。
>
> Go 1.22+ · 仅依赖标准库 · v0.1.0 · Apache-2.0
>
> 运行示例 · 接入 Go · 设计取舍 · 实验结果 · 文档

### 两份修复都通过了公开测试，哪一份破坏了兼容性？

在仓库根目录运行下面的命令。示例使用预设模型，在两个独立的临时目录中执行真实 Go 测试，无需密钥或 Docker。

```sh
go run ./examples/coding
```

两份修复都能正确解析 `"Doe, Jane"` 中的逗号。等 Agent 结束后，示例再加入它没见过的兼容性测试，检查旧接口是否仍能处理空行。

| 修复 | 停止原因 | 公开测试 | 独立兼容性测试 |
| --- | --- | --- | --- |
| `compatible` 保留空行处理 | `completed` | 通过 | 通过 |
| `regression` 删除空行处理 | `completed` | 通过 | **失败** |

**`completed` 表示模型给出了最终答复。应用根据验收结果决定是否接受修复。** 看到 `expected regression detected` 且命令正常退出，表示示例检出了第二份修复的回归。

[查看兼容性断言](../examples/coding/testdata/compat_test.go) · [保存两份归档再离线比较](../examples/coding/README.md#离线比较两份实验) · [让 CI 拦截回归](../examples/coding/README.md#用退出码拦截回归)

## 首页阅读顺序

建议从当前 298 行收敛到约 130～170 行，包含折叠的完整代码。只在首页展开一个主案例和一段 Go 接入代码。

| 顺序 | 读者的问题 | 首页内容与下一步 |
| --- | --- | --- |
| 1. 定位与离线演示 | 这个库解决了什么问题？ | 使用上面的首屏文案。给出可验证的结果，把首次超时重试留到设计章节解释。 |
| 2. 在 Go 应用里使用 Reins | 要实现哪些接口？ | 展示安装、核心调用和可复制的离线程序。给出[真实模型配置](execution.md#openai-适配器)与[流式图书查询](../examples/streaming/main.go)两个入口。 |
| 3. 从运行到验收 | 如何复查结果、比较版本？ | 用一张数据流图串起执行、证据、报告和比较，标出应用负责的部分。将 CSV 的 `TestCompatibility` 回归落到具体检查名。 |
| 4. 设计取舍 | 模型重试、工具中断或两个进程同时恢复时会发生什么？ | 选三个场景，各给一个实现入口和一个可复现的测试。其余能力链接到[核心设计](design.md)。 |
| 5. 实验结果 | 怎么判断一次优化值得采用？ | 展示局部恢复在两类任务上方向相反的结果，附原始数据和范围。再用一行链接到历史缺陷基线。 |
| 6. 文档与项目状态 | 哪些能力能用？还有什么限制？ | 按任务导航，列出适用边界、验证命令、后续工作、[发布说明](releases/v0.1.0.md)和[许可证](../LICENSE)。 |

## 接入与架构怎么展示

保留 `go get github.com/neobinary997/reins`。紧接着展示以下片段，注明调用方已提供 `model`、`tool` 和 `ctx`，所在函数返回 `error`。折叠区沿用[完整离线程序](../README.md#运行最小示例)，保留 `go mod init`、`go run .` 和预期输出 `completed 2`。模型必须读取真实工具结果后再答复。

```go
agent, err := reins.New(model, tool)
if err != nil {
	return err
}
result, err := agent.Run(ctx, "怎么运行测试？")
if err != nil {
	return err
}
fmt.Println(result.Output)
fmt.Println(result.Trace.StopReason, result.Trace.Summary().Steps)
return nil
```

用[图书查询](../examples/streaming/main_test.go)说明同一套接口也适用于业务工具。查询错书架时，运行仍可正常结束，`eval.OutputEquals` 会判失败。若只展示流式预览、未采集最终答复，该检查得到证据不足。

下图表达数据如何流动。包的直接依赖另见[设计表](design.md#包与目录)和[自动检查](../architecture_test.go)。

```mermaid
flowchart TD
    A["Go 应用提供模型、工具与策略"] --> B["Agent.Run / RunWith"]
    B --> C["最终答复与新增消息"]
    B --> D["Trace v1"]
    E["应用独立验收产生的证据"] --> F["eval.Evaluate"]
    D --> F
    F --> G["单次报告"]
    G --> H["按用例组织两组实验"]
    H --> I["eval.Compare 定位逐项回归"]
```

图下给出[逐例比较示例](../eval/compare_example_test.go)的输出。应用把两项测试列为必选，比较器按用例 ID 和检查名定位回归。这里用固定报告展示比较结果，首屏命令则实际执行测试。

```text
passed 1/1 -> 0/1
csv regressed run-a run-b
TestCompatibility pass fail
```

保存的证据可以反复评测，更换模型或提示词需要重新运行。需要多轮对照时，`batch` 可按样本调用应用提供的环境准备与清理函数，再比较两个批次。

## 用失败场景介绍工程取舍

| 问题 | 推荐表述 | 可核对的实现与测试 |
| --- | --- | --- |
| 为什么 4 步有 5 次请求尝试？ | CSV 预设模型模拟首次超时后重试。重试增加一次 Attempt，不多消耗一步。内核与内置 OpenAI 适配器不自动重试。 | [尝试记录](../internal/loop/attempt.go) · [序列化后重评两次，调用次数不变](../internal/loop/attempt_test.go) |
| 工具写到一半被取消，下一轮看到什么？ | 已确认的结果保留。结果未知与尚未执行分别记录，续接会话不会自动重放历史写入。 | [工具调度](../internal/loop/tool.go) · [中断后追问，核对实际写入次数](../session_interrupt_test.go) |
| 两个进程同时批准同一请求会怎样？ | 内置文件存储用硬链接原子领取检查点，只有一个进程能继续。领取后若进程崩溃，应用仍需核对外部写入。 | [文件存储](../checkpoint_file.go) · [双进程竞争测试](../checkpoint_process_test.go) |

[评测输入快照隔离](../eval/eval_test.go) · [并发名额覆盖环境清理](../batch/parallel_test.go) · [各指标独立计算配对数](../batch/compare_test.go)

## 用实测替换模拟收益

建议用 **“少取回旧文件，整次任务就更省 Token 吗？”** 作为标题。第五轮共比较六种策略。下表只比较相同条件下按需取回全文与局部恢复两种策略，按模型版本分别汇总每类任务的输入 Token。

| 任务 | 配对观察 | 局部恢复相对全文条件提示 |
| --- | --- | --- |
| 对照改写前后的示例 | 12 次均只取回目标行，全部答对 | 输入减少 28.33%～38.45% |
| 修复 CSV | 12 次中有 8 次累计取回量达到或超过原文件大小 | 输入增加 8.33%～31.04% |

**查找线索明确时，关键词能定位到一行。普通修复中，大范围读取和重复请求可能抵消收益。** 实验只允许改写一个文件，并在其中加入了 8 KiB 填充注释。百分比范围取自三个模型版本各自的观测值，不能据此推算其他项目的成本。策略实现在[示例实验](../examples/coding/context_test.go)中，SDK 默认保留完整历史。

[实验设计与结果](context-compression.md#第五轮结果) · [逐次数据](testdata/context-runs-v5.csv) · [配对口径](batch.md#跨轮统计比较)

另一个值得保留的例子来自[三道历史缺陷](../benchmarks/coding/README.md#首次真实模型基线)。DeepSeek 单轮实跑中，三份最终代码均通过公开测试和独立验收，其中一题耗尽步数。该基准把正常结束也列为必选项，任务通过 2/3。这与开头的 CSV 案例相互补充，说明验收规则如何影响结论。

## 现有内容的去留

| 现有内容 | 处理方式 |
| --- | --- |
| 安装、OpenAI、流式、会话、审批的分段教程 | 首页保留默认安装和完整离线示例。将本地 `replace` 用法收进[发布说明](releases/v0.1.0.md)，增量接入细节归入[执行指南](execution.md)和[检查点指南](checkpoints.md)。 |
| 包清单、所有验证命令 | 用任务导航替代重复说明，链接到[包与目录](design.md#包与目录)、[离线评测](evaluation.md)、[实验比较](experiments.md)、[批量执行](batch.md)和[开发验证](development.md#验证与提交)。首页只保留 `go test ./...` 和 `bash scripts/check-offline.sh`。 |
| 三阶段完成清单、模拟的 18/20 示例 | 已交付项由[更新日志](../CHANGELOG.md)与场景测试承接。Roadmap 只保留原有待办，即在同一任务集分别比较模型和提示词。[单题试跑](../benchmarks/coding/efficiency.md#qwen-单题试跑)单列为探索。 |
| 性能数字、标志来历 | 保留[固定快照的性能实测](performance-results.md)链接，避免把示例首行反馈速度写成模型推理速度。标志说明压成页脚一句。 |

首页明确三条使用边界。内置适配器支持 Chat Completions。单次运行的工具串行执行，文件工具和 Docker 环境由应用提供。Trace 默认省略正文，检查点保留原始上下文，存储需受访问控制。

## 改版验收

- 在仓库根目录运行主示例，核对两组 `completed`、公开测试均通过、兼容性一过一败及正常退出。用 `bash scripts/check-offline.sh` 核对门禁的正反例。
- 从首页复制完整 Go 程序，验证工具返回值和 `completed 2`。在 GitHub 预览中检查窄屏表格、图、折叠代码和导航。
- 保留 `#在-go-应用里使用-reins`、`#流式输出`、`#roadmap`，或同步更新[发布说明](releases/v0.1.0.md)、[执行指南](execution.md)和[设计记录](design.md)中的反向链接。
- 数字附原始记录和比较条件。区分预设模型、真实模型的单次观察与 SDK 默认行为。首页改版后移除这份过渡方案，避免维护两份首页。
