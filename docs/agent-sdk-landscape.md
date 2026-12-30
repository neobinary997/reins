# Go Agent SDK 调研与 Reins 的差异化机会

2026-12-30 · 对照 [Reins v0.2.0](releases/v0.2.0.md) · 本文用于产品讨论，不承诺版本范围。

**最值得验证的定位是，给需要修改真实状态的 Go Agent 提供一个轻量执行引擎，让开发者能控制动作、核对结果、复查回归。** 对个人用户，真实状态可能是本地代码和 Git 提交。对企业，可能是工单、订单或部署记录。两类应用遇到同一个问题，操作中断后，谁知道哪些事已经发生、哪些还可以继续做？

## 选型结论

| 开发者手头的工作 | 今天值得先试的项目 | Reins 有机会被选中的条件 |
| --- | --- | --- |
| 尽快搭出能读写仓库、执行命令的 Go 助手 | Eino DeepAgents。已有自己的终端和工具时，也看 Fantasy | 能复用现有 Go 函数和权限策略，中断后能看懂工作区还要核对什么 |
| 在已有 Go 服务里增加可审批的自动化操作 | tRPC-Agent-Go、Google ADK Go | 不必搬迁会话、存储和鉴权体系，少写处理暂停、取消、重复审批的代码 |
| 需要批量评估提示词或模型 | tRPC-Agent-Go、Genkit、Google Agents CLI | 已有测试报告或业务核对结果，希望本地复查，能追到具体运行和失败的检查 |
| 只要一个轻量库，想自己控制调用循环周边行为 | Fantasy、Gollem，也应把手写 Go 循环作为对照 | 除了依赖少，还能省下处理异常路径、证据保存和回归测试的工作 |

这些是按需求给出的试用建议。选择七个 Go 项目覆盖执行库、编排框架、开发工具和邻近方案，另选五个产品或跨语言参照。查阅官方文档、Go 包文档和公开源码，只有 Reins 在本机复验。未比较下载量、市场占有率、性能或生产事故率。标注版本的引用对应指定版本，其余为调研日文档或默认分支，可能先于稳定版。未找到文档不视为不支持。

## Go 生态中最有参考价值的设计

### Eino · 把端到端能力交给应用选用

[DeepAgents](https://www.cloudwego.io/zh/docs/eino/core_modules/eino_adk/agent_implementation/deepagents/) 在 ChatModelAgent 之上提供任务拆解、文件工具、可选 Shell、子任务委派和大输出落盘。开发者要提供相应后端。[ToolsNode 源码](https://github.com/cloudwego/eino/blob/main/compose/tool_node.go) 的默认路径支持并行，可改串行。[ADK Runner](https://github.com/cloudwego/eino/blob/main/adk/runner.go) 还支持从检查点恢复、指定恢复目标。

这抬高了 Coding Agent 示例的门槛。能在临时目录修一道预设题，离开发者选定仓库、接上自己的工具、边跑边改主意还有距离。值得借鉴的是通用执行和场景工具可以分层提供。文件系统和 Shell 的边界仍由具体应用控制。

### tRPC-Agent-Go · 最值得正面对照的 Go 框架

[工具](https://trpc-group.github.io/trpc-agent-go/tool/)支持从 Go 参数生成模型需要的参数说明、并行执行、重试和 MCP 接入。[会话](https://trpc-group.github.io/trpc-agent-go/session/)按应用、用户和会话组织，提供 SQLite、Redis、PostgreSQL 等实现。[评测](https://trpc-group.github.io/trpc-agent-go/evaluation/)覆盖多轮、重复、规则判分和模型判分。[Trace 模式](https://trpc-group.github.io/trpc-agent-go/evaluation/evalset/)能跳过被测 Agent 的推理，直接使用已有对话，判分器若调用模型仍会产生请求。

更重要的是它也处理了困难的中断情形。[Runner 文档](https://trpc-group.github.io/trpc-agent-go/runner/)区分用户发来新消息和显式要求继续执行。对于文档指定的同一 Responses 模型和普通函数调用，新消息可沿用已保存结果，对缺失结果标明未知。显式恢复则可能执行仍待处理的调用。并行调用的结果逐个保存还是合并保存，会影响中断时能保留多少信息。[取消说明](https://trpc-group.github.io/trpc-agent-go/cancellation/)还区分停止调度、底层退出和持久化完成。

因此，不能把“能评测”“认识未知结果”或“工具可恢复”单列为 Reins 独有优势。值得比较的是在不同模型下，调用方要写多少逻辑，才能稳定区分没启动、结果未知和已确认，并保留可复查的记录。

### Google ADK Go · 会话服务和上下文管理

[ADK Go v2.9.2 Runner](https://pkg.go.dev/google.golang.org/adk/v2@v2.9.2/runner) 接收会话服务，按用户和会话执行并返回事件流，可配置上下文压缩。[Go 项目](https://github.com/google/adk-go)支持多 Agent 组合。另一个配套工具 [Google Agents CLI](https://google.github.io/agents-cli/guide/evaluation/) 提供 Go 项目模板的评测入口，能生成轨迹、重新打分、对比报告，判分使用 Gemini 平台的评测 SDK。

这两层要分开看。企业接入的关键是让应用能替换会话服务。开发工具可以独立分发。Reins 的机会是让已经有数据库和测试体系的 Go 服务也容易接入，并保留无需云端判分的路径。

### Fantasy · 从真实编程助手反推 SDK

[Fantasy](https://github.com/charmbracelet/fantasy) 为 Crush 开发，统一多个模型服务。[v0.48.6 API](https://pkg.go.dev/charm.land/fantasy@v0.48.6) 提供普通工具和可并行工具。[同版本源码](https://github.com/charmbracelet/fantasy/blob/v0.48.6/agent.go) 中，应用可在每步准备时调整消息、模型、系统指令和可用工具。

这个对照最能说明 Reins 的一个实际缺口。用户刚说“接下来只读”，应用需要同时改变模型看到的工具和执行时的权限。前者减少无效请求，后者真正阻止写入。二者不能互相替代。

### 另外三个值得保留的 Go 对照

| 项目 | 已核实的能力 | 对 Reins 的启示 |
| --- | --- | --- |
| Genkit Go | [工具定义](https://genkit.dev/docs/go/tool-calling/)从 Go 输入输出类型推导参数结构，多工具可并发，支持中断和进度。可在[开发界面](https://genkit.dev/docs/go/evaluation/)准备数据集，也可直接评估已有输入输出 | 接入普通业务函数的体验、调试和评测入口会直接影响首次使用 |
| Gollem（fugue-labs） | [项目说明](https://github.com/fugue-labs/gollem)区分只导入标准库的核心包和带扩展依赖的模块。[参考手册](https://github.com/fugue-labs/gollem/blob/main/docs/REFERENCE.md)提供轨迹检查、分支、差异比较和评测扩展。严格回放会检查记录配对 | “轻量 + Trace + 评测”已有相似产品。Reins 把第三方导出依赖拆到另一个 Go 模块，差异可以直接检查 |
| LangChainGo | [Executor 源码](https://github.com/tmc/langchaingo/blob/main/agents/executor.go)展示记忆、工具、迭代上限、取消和中间步骤。耗尽迭代返回 ErrNotFinished | Go 调用者会如何理解错误值得关注。Reins 步数耗尽时错误可以为空，接入示例必须展示停止原因 |

## 其他生态能教我们什么

| 参照 | 可借鉴的具体行为 |
| --- | --- |
| Pi（TypeScript） | [核心循环](https://github.com/earendil-works/pi/blob/main/packages/agent/README.md)区分并行完成事件顺序和写回模型的结果顺序。[编程 SDK](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/sdk.md)让用户选择在本轮工具结束后插话，或等当前任务结束再发下一条。持久化会话树属于上层 SDK |
| Claude Agent SDK（Python、TypeScript） | [复用 Claude Code 的进程和工具](https://code.claude.com/docs/en/agent-sdk/overview)，[权限规则与回调](https://code.claude.com/docs/en/agent-sdk/permissions)配合，[会话](https://code.claude.com/docs/en/agent-sdk/sessions)支持继续、恢复、分支。恢复对话本身不能撤销文件改动 |
| OpenAI Agents SDK（Python） | [审批状态](https://openai.github.io/openai-agents-python/human_in_the_loop/)可序列化并在决定后继续。[测试工具](https://openai.github.io/openai-agents-python/beta/testing/)能以预设模型验证编排。测试替身可以成为 SDK 使用体验的一部分 |
| LangGraph（Python） | [中断说明](https://docs.langchain.com/oss/python/langgraph/interrupts)明确恢复时会从该节点开头重新运行，提醒开发者保证中断前的操作可重复。对比恢复能力要先说清会重跑哪段代码 |
| Docker Agent（产品参照） | [评测命令](https://docs.docker.com/ai/docker-agent/features/evaluation/)可从记录的会话定义问题、预期工具调用和判定标准，在隔离容器中重新执行并重复采样。这和拿已保存的证据重新判分解决不同问题 |

## 回到 Reins，沿着两个用户的操作看差距

### 个人开发者在终端修一个 Bug

开发者让助手看三个文件、修复错误，看到它准备改配置时补充“只改解析器”。稍后按下取消，第二天想知道哪些文件已经动过。

| 操作 | v0.2.0 能做什么 | 应用今天还要做什么 |
| --- | --- | --- |
| 接模型、注册读文件工具 | [内置 OpenAI Chat Completions 适配器](execution.md#openai-适配器)，也能自定义模型 | 其他协议需适配。像[文件工具示例](../examples/coding/tools.go)一样写参数说明、解码和校验。接 MCP 服务要自行桥接 |
| 同时读取三个文件 | 单轮可以返回多个请求，按顺序执行。[批量并发](batch.md#有限并发)作用于独立样本 | 无法直接声明安全的读操作可并行。应用自己合并读取时还要处理单项失败和记录 |
| 看到进度，临时要求停止写配置 | [执行事件、文本预览、执行前检查](execution.md#配置一次运行)可用。应用能更新权限并拒绝尚未执行的写入 | 同一 Session 的新输入会排队。缺少把新要求送进当前运行下一次决策的标准方式。插话也不能撤回已发生的写入 |
| 测试日志很长 | 可在模型包装层调整发出的请求 | [模型输入快照](execution.md#模型输入的采集边界)记录包装层修改前的内容。要解释实际发给模型的内容，还需自己留证。没有通用的逐步输入准备入口 |
| 次日重新打开 | 有[内存会话、历史快照和中断结果](execution.md#会话与历史快照)，明确暂停的运行可用检查点续接 | 应用持久化普通历史，重建会话，核对 Git 差异。命令执行中直接杀掉进程无法靠上一个暂停点推断最终文件状态 |

**对用户的实际影响**是，即使已经有模型和工具，仍需为一个交互式助手编写较多控制逻辑。这里最值得试的是接入工具、运行中补充要求、再次打开会话能否共用一条简单路径。并行读取的速度收益需要另测，尤其要确认模型是否经常一次请求多个独立读取。

### 企业平台审批一笔退款

客服查询订单后提交退款，两个审批进程同时处理同一请求。退款服务可能已扣款，但连接在收到结果前断开。

1. **审批之前。** 应用根据租户、用户和订单决定是否允许操作。Reins 能在工具执行前暂停。检查点包含原始上下文，应用仍需负责访问隔离和保留期限。
2. **并发批准。** [文件存储](checkpoints.md#存储与故障边界)用硬链接保证同一检查点只能被领取一次。[双进程测试](../checkpoint_process_test.go)核对已完成的第一项操作没有重做，第二项只在批准后执行一次。多机部署需提供具备同等领取语义的共享存储。
3. **写入途中取消。** 若进程仍在运行且工具协作返回取消，Reins 可在历史里区分已确认、未启动和结果未知。若进程直接崩溃，可能没有终态记录。应用要用业务流水号向退款系统查证，不能把领取一次当成只扣款一次的保证。模型以后也可能提出新的同类请求。
4. **事后验收。** 应用把账本核对结果按运行 ID 交给[离线评测](evaluation.md)。审批通过、工具返回成功、账本只发生一次有效扣款是三个独立问题。会话服务、审批人身份、业务幂等和账本始终归应用。当前[检查点](execution.md#检查点)仅支持相同 SDK 版本，滚动升级要处理仍等待审批的任务。

这是基于现有机制推演的业务例子。实际复验用本地文件和模拟写入，未接入支付服务或部署多机平台。

## 哪些优势已经有证据

| 已验证的事实 | 为什么有用 | 不能据此推断 |
| --- | --- | --- |
| [根模块](../go.mod)指定 Go 1.22，无第三方依赖。[集成模块](../integrations/go.mod)独立发布 | 现有服务可以只引入执行、记录和评测，导出按需选择 | 运行更快、内存更低，或所有集成都支持 Go 1.22 |
| [中断后追问](../session_interrupt_test.go)保留调用与结果配对，历史不会被自动重放 | 可以解释哪些调用没有开始，哪些需要另行核查 | 任意崩溃都能恢复，或者系统能自动消除重复写入 |
| [重试测试](../internal/loop/attempt_test.go)分开记录 4 次决策和 5 次请求尝试。失败尝试缺少用量时，预算检查可判为证据不足 | 模型看似只走了四步，实际可能已产生更多请求 | 适配器没报告的重试也能被自动发现，或 Token 等于账单 |
| [CSV 验收](../examples/coding/acceptance_test.go)能在项目删除后根据归档重新判分，拒绝串用其他运行的报告 | 业务测试可以独立于模型判断，并在本地重复检查 | 默认 Trace 足以复原所有请求。重新评测需要相应证据，换模型要重新跑 |
| [跨轮比较](batch.md#跨轮统计比较)保留缺失样本，分开计算覆盖率、配对通过率和共同通过样本的效率 | 候选少做了一题不会被直接算成节省资源 | 小样本足以证明效果更稳定 |

还有一个容易被低估的限制。外部团队如果已经用其他框架执行 Agent，不能直接把任意日志交给 Reins 评测。[评测输入](evaluation.md#准备输入)要求 Trace v1 和正确关联的证据。若把通用评测独立推广，就要承担数据转换、缺失字段解释和跨框架兼容成本。对已经使用 Reins 执行的团队，这些关联有一部分在运行时就已建立，剩下的关键工作是让应用容易提供独立证据。

### 一次可以复现的验收

本次在 macOS arm64、Go 1.27.5 上复验。工作区基线为 `22fed98`，与 v0.2.0 标签之间只有文档变更。预设模型执行真实 Go 测试，不访问模型服务。

| CSV 修复 | 正常结束 | 决策 / 请求尝试 / 工具调用 | 公开测试 | 独立兼容性测试 |
| --- | --- | --- | --- | --- |
| 保留原有空行语义 | 是 | 4 / 5 / 4 | 通过 | 通过 |
| 删除原有空行处理 | 是 | 4 / 5 / 4 | 通过 | 失败 |

两次运行的表面指标完全相同。第二份修复会让原本可用的空行输入失效。脚本接受第一份，并确认第二份被退出码 1 拦下。验收测试还覆盖报告缺失、损坏和归属错误，三者处理不同。以下命令在仓库根目录执行。

```sh
export GOPROXY=off GOTOOLCHAIN=local
go test -count=1 -v -run '^(TestSessionInterruptedBatch|TestCheckpointResumeAcrossProcesses|TestCompareRequiredEvidence|TestCompareMissingAndPartialReports|TestCompareRepeatedBatches|TestCompareUnknownAndUnreported|TestCompareRejectsIncompatibleBatches)$' . ./eval ./batch
go test -count=1 -v -run '^(TestVisibleRetry|TestFailedAttemptUsage|TestCodingAgent)$' ./internal/loop ./examples/coding
bash scripts/check-offline.sh
```

## 差异化假设与反证方法

**通用评测值得保留为一等能力，但独立 CLI 的存在很难成为开发者换 SDK 的理由。** 最有希望的差异在于，开发者用很少的额外代码就能把实际操作、异常状态和独立验收关联起来。现有证据证明各个环节可用，还没有证明它们拼起来比其他框架更省事。

| 待验证的假设 | 公平对照 | 什么结果会改变判断 |
| --- | --- | --- |
| 个人开发者更容易控制正在工作的助手 | 用 Reins、Fantasy、Eino 接相同的预设模型和文件工具。固定时点发来“只读”，观察下一次模型请求、是否仍有写入、事件和重启后的历史 | 如果应用还得自己维护第二套循环，或对照同样简单，优先解决接入摩擦，暂不宣传交互优势 |
| 企业可以少写一套异常处理 | 用 Reins、tRPC-Agent-Go 和手写 Go 循环，接同一个模拟账本。分别测重复审批、写入前取消、已写入但回执丢失、进程退出 | 如果无法从记录决定下一步是继续、停止还是人工核查，或必须完全靠应用日志，先改进可核查性 |
| 原生评测让日常改动更容易验收 | 相同测试报告下，对照 tRPC-Agent-Go 的 Trace 评测与 Reins。加入缺失报告、错绑运行、候选漏跑和兼容性回归 | 若同等工作量即可准确处理，通用评测应作为配套能力，竞争重点回到执行体验 |

每组同时记录首次接入所需的自写代码、额外服务、对调用循环的复制、异常分支和实际副作用次数。区分框架提供、官方扩展提供和应用自写。先用相同的固定输入验证行为，再决定是否值得实跑模型。本文不据此确定 v0.3.0 功能清单。
