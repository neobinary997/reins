# Reins 更新日志

## 开发中

- 新增可选的 [`repeat.Policy`](docs/repetition.md)，可单独观察重复操作，或通过 `RunOptions.DecisionHint` 在下一次请求提示。提示默认关闭，恢复检查点时需保持开关一致。
- 新增可选的 [`window.Policy`](docs/execution.md#可选的请求窗口)，按估算结果裁剪旧工具正文，保留完整历史和检查点。支持按行摘录、自定义摘要及严格超限停止。
- `RunOptions.MaxTokens` 为单次运行设置可选的输入与输出总量阈值。达到阈值或用量不足以确认余额时，处理完当前批次后停止后续模型调用。[预算和恢复](docs/execution.md#统计尝试与用量)包含重试及审批前的已知用量。
- Trace v1 新增可选的 `MaxTokens` 和两种受控停止原因。启用预算时需使用支持新终态的导出器和[检查点格式](docs/execution.md#检查点)。

## v0.3.0 · 2026-12-31

[发布说明与升级步骤](docs/releases/v0.3.0.md) · [GitHub Release](https://github.com/neobinary997/reins/releases/tag/v0.3.0)

与[候选版 v0.3.0-rc.1](docs/releases/v0.3.0-rc.1.md) 相比仅更新文档。以下为相对 v0.2.0 的变化。

- `Agent.RestoreSession` 从已提交的轮次恢复会话。`Resume` 支持 `reins.Cancel` 结束暂停的运行。人工和策略拒绝可通过 `RejectionReason` 说明理由，正文会进入会话。
- `NewTool` 从扁平结构体生成参数定义并校验输入。可选启用[有限并行和工具进度](docs/execution.md#有限并行)，默认仍串行。
- [运行中插话](docs/execution.md#运行中插话)在批次间交付，后续任务由应用排队。`PrepareMessages` 可按步处理模型输入副本，不改已提交历史。
- 根模块保持 Go 1.22 和标准库依赖。升级时用具名字段构造 `RunOptions`。Trace v1 增加终态 `preparation_error`，使用新准备策略时请同步更新可选导出器。升级前先按[兼容性约定](docs/execution.md#检查点)处理旧检查点。

## v0.2.0 · 2026-12-30

[发布说明与升级步骤](docs/releases/v0.2.0.md) · [GitHub Release](https://github.com/neobinary997/reins/releases/tag/v0.2.0)

- 新增独立的 [integrations 模块](docs/releases/v0.2.0.md#安装发布版本)（Go 1.26+），支持将终态 Run 同步导出到 [OpenTelemetry Collector](docs/integrations/opentelemetry.md)，保留请求重试、工具状态和用量完整性。
- 新增 [Langfuse v4 接入](docs/integrations/langfuse.md)，支持已有报告补分、分轮实验与逐例比较。默认不发送正文、证据或判定理由。
- 新增 CSV 归档导出示例和子模块离线 CI。根模块仍支持 Go 1.22，无新增依赖，执行、归档和回归门禁不变。

## v0.1.0 · 2026-12-30

首个面向 Go 开发者的试用版本。安装方式、适用范围和从本地源码切换的步骤见[首版发布说明](docs/releases/v0.1.0.md)。

### 新增

- `reins` 和 `model` 支持自定义模型、串行工具调用、步数限制、上下文取消、执行事件和内存会话。
- `providers/openai` 支持 Chat Completions 文本回复、函数工具调用和流式文本预览。
- `reins` 支持工具执行前审批、在完整步骤之间暂停，以及通过一次性领取的检查点跨进程恢复。
- `trace` 提供 Trace v1、内容采集控制、请求尝试记录和用量汇总。
- `eval` 支持结合外部证据离线检查运行结果，按用例比较两组实验。`batch` 支持按样本准备和清理环境、重复运行、有限并发、归档和跨轮比较。

### 兼容性

最低 Go 版本为 1.22。Go API、Trace v1 和检查点分别遵循[兼容性约定](docs/execution.md#兼容性)。
