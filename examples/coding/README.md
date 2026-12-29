# 用 Coding Agent 修复 CSV 解析

在仓库根目录执行以下命令。默认使用预设模型，依赖本机 Go 工具链。

```sh
go test -count=1 -v ./examples/coding
go run ./examples/coding -out "$(mktemp -d)"
```

原始 [ParseLine](testdata/project/parser.go) 用逗号直接分割字符串，遇到 `"Doe, Jane"` 就多拆一个字段。[公开测试](testdata/project/parser_test.go)覆盖引号内逗号和双引号转义。[独立测试](testdata/compat_test.go)检查空输入仍然返回非 nil 的空切片和 nil 错误。

| 临时项目 | TestCSV | TestCompatibility |
| --- | --- | --- |
| 初始快照 | fail | pass |
| 保留空行处理 | pass | pass |
| 去掉空行处理 | pass | fail |

预设模型按实际工具结果决定下一步，先搜索和读取，再写入预设修复、运行公开测试并答复。它显式模拟第一次请求超时后重试。两次 Run 都应正常结束，各有 4 个 Step、5 个 Attempt 和 4 个工具调用。命令确认第二次出现预期回归后正常退出。

应用在 Run 结束后才安装独立测试，以 `go test -json` 重新执行两项测试。缺失报告会让依赖它的检查返回证据不足，损坏的报告或没有执行到指定测试会产生检查错误。[端到端测试](acceptance_test.go)还会移除临时项目、读回 JSON 并重复离线评测。预设实验验证执行和判定流程，不能证明真实模型的修复能力。

## 排查失败

按命令打印的 Run ID 打开对应 JSON 文件。先看 `Report.Results` 与 `Report.Errors`，再看 `Input.Trace.Steps` 中各步的请求尝试和工具状态。第二次运行的第一次超时已恢复，实际失败原因可以从 `Input.Evidence` 的 TestCompatibility 输出和 `Source` 中缺少的空行分支确认。

默认 Trace 不含模型输入，因此 `instruction` 检查给出 `insufficient_evidence`。指定 `-out` 后，归档还包含合成任务、最终示例源码与测试报告，分享前应检查其内容。
