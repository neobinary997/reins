# Reins 开发指南

Reins 是可嵌入 Go 应用的 Agent Harness SDK，核心包保持领域无关。默认用中文沟通，Go 标识符和导出符号的文档注释用英文。

- 本文件只保留通用约定和阅读指引。详细规则、步骤和示例放在 `docs/`，在这里注明何时查阅。
- 每完成一个小任务或独立功能点，验证后立即单独提交，相关测试和文档随实现一起提交。

## 按任务读取

- 确认产品范围和进度时，查 [README](README.md)。只有验证通过的能力才能标为已完成。
- 决定功能归属、依赖或公开 API 时，先读[架构原则](docs/principles.md)。
- 修改 Go 行为时，对照[核心设计与验收标准](docs/design.md)的相关章节和[实现约定](docs/development.md#实现约定)。
- 编写测试时，参考[执行行为测试](docs/development.md#执行行为测试)。提交和交付前，按[验证与提交](docs/development.md#验证与提交)检查。
- 审查设计或代码契约时，使用 [`$reins-review`](.agents/skills/reins-review/SKILL.md) 或按其步骤审查。遇到漏检或返工时，参考[复盘与改进](docs/development.md#复盘与改进)。
