# Coding Agent 历史缺陷任务

每道题从 Reins 的真实修复提交提取。先验证题目能否识别不完整的修复，再交给 Agent 做实验。这里仅运行仓库内的可信历史代码和对照补丁，未接入模型，也没有执行任意候选代码的沙箱。

## 离线复验

在仓库根目录执行。需要 Go 1.22 或更高版本、Git、tar，以及任务中指定的修复提交和父提交。无需切换分支、Docker 或模型凭证。

```sh
REINS_TEST_HISTORY=1 go test -count=1 -v ./benchmarks/coding
```

只跑一题时加上 `-run '^TestHistoricalTasks$/^eval-snapshot-isolation$'`。普通 `go test ./...` 只检查任务定义和文件是否存在，跳过历史复验，便于在浅克隆中运行。显式开启后，缺少 Git 对象会报错。新建或修改补丁后用 `-count=1` 避免复用测试缓存。

| 版本 | 目标包原有测试 | 独立验收 |
| --- | --- | --- |
| `original` 父版本 | 通过 | 在指定断言失败，复现缺陷 |
| `reference` 历史修复 | 通过 | 通过 |
| `regression` 不完整修复 | 通过 | 在指定断言失败，识别遗漏 |

[复验测试](history_test.go)为每组创建独立临时目录。公开阶段运行目标包全套默认测试，并确认指定的公开测试通过。随后安装独立验收，只运行指定测试。预期失败时同时核对退出码、测试名、失败事件和断言文本。编译失败、没有匹配的测试或跳过都不能作为复现证据。

## 任务清单

| 任务与来源 | 独立验收 | 不完整修复遗漏了什么 |
| --- | --- | --- |
| [评测快照隔离](testdata/eval-snapshot-isolation/prompt.md) · `d650177` | 回调通过闭包改写原始输入，再核对后续检查、预算与汇总 | 只复制 Trace，证据和用例元数据仍会变化 |
| [CSV 验收顺序](testdata/csv-acceptance-order/prompt.md) · `85cf360` | 用真实 Go 测试生成报告，再调整诊断项的位置或移除必选项，核对命令是否正确识别回归 | 只修复测试进程退出码的处理，命令最终判定仍依赖顺序 |
| [批量执行误收暂停记录](testdata/batch-paused-run/prompt.md) · `80d6e2a` | 核对采集、评测、清理、并发调度与导出，保留快照供单独评测 | 只检查暂停状态，漏掉仅有暂停原因的记录 |

CSV 原版没有后来新增的判定函数。[验收补丁](testdata/csv-acceptance-order/acceptance/reorder.patch)仅在临时副本的评测器返回报告前改变结果排列或移除一项。[验收测试](testdata/csv-acceptance-order/acceptance/order_test.go)通过已有命令入口验证结果，允许不同的修复写法。

## 如何提取一题

在 `testdata/<任务 ID>/` 下提供四部分。目录名是稳定的任务 ID。

- `prompt.md` 用 Issue 描述现象、约束和公开测试命令。只向 Agent 提供这段需求和原始项目快照。
- [task.json 示例](testdata/eval-snapshot-isolation/task.json)固定修复提交 `fix`。用 `git archive` 从其父版本导出 `go.mod` 和 `paths` 指定的源码与依赖。参考组只从修复提交取目标包内的 `referenceFiles`，保留原测试。无需保存重复源码或按参考补丁比对答案。
- `regression.patch` 提供一个能通过公开测试的部分修复。补丁路径相对快照根目录，使用 `git diff -U0` 生成。
- `acceptance/` 的 `*_test.go` 安装到目标包，必要的 `.patch` 只在验收阶段应用。用父版本已有的接口测试可观察行为，`acceptanceTest` 和 `failure` 分别指定顶层测试名和预期失败断言片段。

任务清单、Git 历史、对照补丁和独立验收都留在项目快照外。历史修复只证明任务有已知可行解。模型、工具和预算将在实际运行实验时单独固定。
