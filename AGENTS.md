# Reins 开发指南

Reins 是可嵌入 Go 应用的 Agent Harness SDK，核心包保持领域无关。默认用中文沟通，Go 标识符和导出符号的文档注释用英文。

- 本文件只保留通用约定和阅读指引。详细规则、步骤和示例放在 `docs/`，在这里注明何时查阅。
- 每完成一个小任务或独立功能点，验证后立即单独提交，相关测试和文档随实现一起提交。

## 按任务读取

- 确认产品范围和进度时，查 [README](README.md)。只有验证通过的能力才能标为已完成。
- 开发 v0.4.0 时，先看[开发计划与验收目标](docs/v0.4.0-plan.md)，核对当前里程碑、实验基线和待验证项。
- 回查 v0.3.0 或处理 Spur 集成反馈时，查[版本计划与交接](docs/v0.3.0-plan.md)，区分 SDK 和独立应用的职责及验收进度。
- 决定功能归属、依赖或公开 API 时，先读[架构原则](docs/principles.md)。
- 修改 Go 行为时，对照[核心设计与验收标准](docs/design.md)的相关章节和[实现约定](docs/development.md#实现约定)。
- 修改评测器、验收条件或基准任务时，查阅[离线评测](docs/evaluation.md)和[端到端验收](docs/development.md#端到端验收)。
- 建立基线或评估策略收益时，查阅[实验设计与结果解释](docs/experiments.md#实验设计与结果解释)和[跨轮统计比较](docs/batch.md#跨轮统计比较)。
- 编写测试时，参考[执行行为测试](docs/development.md#执行行为测试)。提交和交付前，按[验证与提交](docs/development.md#验证与提交)检查。
- 审查设计或代码契约时，使用 [`$reins-review`](.agents/skills/reins-review/SKILL.md) 或按其步骤审查。遇到漏检或返工时，参考[复盘与改进](docs/development.md#复盘与改进)。
