# Reins 更新日志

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
