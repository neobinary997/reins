# v0.4.0 M0 离线实验清单

以下批次均用预设模型，不需要密钥。SDK 固定为 v0.3.0 的 `304c842e5f148d641cffeb72dd891ff8b461dbad`。样例使用 `497c068` 对应的运行器源码和相同的 SDK 源码，在 macOS arm64、Go 1.27.5 下采集。隔离测试使用本机 `golang:1.25-alpine`，镜像 ID 为 `sha256:1ae0735f00daffa3aaf1363a5184c0d2dc55c78e3db4ec70241cdac97bf84b59`。容器断网、源码只读，资源限额见 [dockerArgs](../../sandbox.go)。

| 题组 | 输入、工具和检查 | 固定条件 |
| --- | --- | --- |
| `reins-history-v1` | [三题目录](../../testdata)，各用 `task.json` 的修复父提交和指定路径。题面来自同目录，测试名、回归断言和独立检查也在其中 | [参考](../../configs/reference.json) / [反例](../../configs/regression.json)，一轮并发 2，每题 20 步、5 分钟 |
| `reins-long-log-v1` | [长日志](../../long_log.go)，在同一评测快照中增加 401 行日志。独立检查沿用 `eval-snapshot-isolation`，单独计分 | [参考](../../configs/long-log-reference.json) / [反例](../../configs/long-log-regression.json)，一轮串行，每题 20 步、5 分钟 |
| `csv-revision-v1` | [CSV 追问](../../../../examples/coding/revision_baseline_test.go)，固定旧版读取、新版写入历史和两个只读工具，要求正常结束且新旧行逐字匹配 | 独立临时项目，一轮串行，3 步、3 分钟。完整保留、局部取回、丢弃旧值、只答新版、顺序颠倒各一组 |

两组修复都使用 [scripted-repair](../../scripted.go)，无系统提示、无裁剪、无重复提示。五个[工具](../../tools.go)和[三项必选检查](../../checks.go)固定。预设模型不报告用量，单次及整批 Token 限制均关闭。单独用 [审批恢复](../../run_budget_baseline_test.go) 固定单次阈值 100 和 [HTTP 测试](../../budget_test.go) 固定整批阈值 10、4、50，互不混算。真实模型、版本和额度留待 M4 单独冻结，不能把本目录的产物纳入真实模型比较。

## 复验

在仓库根目录执行。第一条只读本目录两份脱敏样例，无需 Docker。其余命令分别核对双版本构建和真实隔离测试。重采时按[归档步骤](../../README.md#运行和归档实验)使用新的输出路径。

```sh
dir=benchmarks/coding/baselines/v04-long-log
go run ./cmd/codingbench compare "$dir/reference.json" "$dir/regression.json"
bash scripts/check-v04-baseline.sh
REINS_TEST_DOCKER=1 go test -count=1 -run '^TestDocker(HistoricalTasks|LongLog)$' ./benchmarks/coding
```

[参考归档](reference.json) 和 [反例归档](regression.json) 都有 5 次模型调用、4 次工具执行，均正常结束并通过公开测试。独立验收从通过变为失败，只有一个回归，效率指标均为零配对。默认归档不包含模型正文或原始验收证据。修改题面、工具、隔离、限额或检查时须换套件版本并重采双方。更新 SDK 或策略时记录两侧提交和同一份基准指纹。
