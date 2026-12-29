# 用 Coding Agent 修复 CSV 解析

在仓库根目录执行以下命令。默认使用预设模型，依赖本机 Go 工具链。

```sh
go test -count=1 -v ./examples/coding
go run ./examples/coding -out "$(mktemp -d)"
```

原始 [ParseLine](testdata/project/parser.go) 用逗号直接分割字符串，遇到 `"Doe, Jane"` 就多拆一个字段。[公开测试](testdata/project/parser_test.go)覆盖引号内逗号和双引号转义。[独立测试](testdata/compat_test.go)检查函数签名、普通行、连续和首尾空字段，并确认空输入仍然返回非 nil 的空切片和 nil 错误。即使变成可变参数后仍可用一个字符串调用，签名变化也会使独立测试失败。

| 临时项目 | TestCSV | TestCompatibility |
| --- | --- | --- |
| 初始快照 | fail | pass |
| 保留空行处理 | pass | pass |
| 去掉空行处理 | pass | fail |

两个预设项目在独立目录内并行执行。每个项目内部的工具按原顺序执行。预设模型按实际工具结果决定下一步，先搜索和读取，再写入预设修复、运行公开测试并答复。它显式模拟第一次请求超时后重试。两次 Run 都应正常结束，各有 4 个 Step、5 个 Attempt 和 4 个工具调用。命令确认回归组出现预期失败后正常退出。

stderr 实时显示带项目名的模型、工具和验收进度，不含消息、工具参数或测试输出。stdout 按 `compatible`、`regression` 顺序汇总。每组的 `duration` 仅计 Run，`acceptance` 计独立测试与评测，`elapsed` 从创建项目计到取得结果。`total` 为整个批次的墙钟时间，包含归档与清理。两个项目的耗时有重叠。出现失败时，`first_failure` 给出按报告顺序首个失败的检查，`expected regression detected` 表示对照生效。

应用在 Run 结束后才安装独立测试，以 `go test -json` 重新执行两项测试。命令按 `TestCSV` 和 `TestCompatibility` 两个检查名核对预期结果，调整报告顺序不会改变验收结论。缺失报告会让依赖它的检查返回证据不足，损坏的报告或没有执行到指定测试会产生检查错误。[端到端测试](acceptance_test.go)还会移除临时项目、读回 JSON 并重复离线评测。预设实验验证执行和判定流程，不能证明真实模型的修复能力。

## 排查失败

指定 `-out` 后，按命令打印的 `archive` 路径打开对应的 `<RunID>.json`。先看 `Report.Results` 与 `Report.Errors`，再看 `Input.Trace.Steps` 中各步的请求尝试和工具状态。在 `regression` 组，第一次超时已恢复。查看 `Input.Evidence` 中的 `TestCompatibility` 输出，再对照 `Source`，可以确认修复漏掉了空行分支。

[`first_model_call`](acceptance.go) 在首次请求成功或首次超时后重试一次成功时通过。请求成功后，回复仍可能未通过校验。例如归档只留下首次超时，但模型调用还有 `length` 结束原因，说明收到过截断的回复，缺少重试记录时只能判为证据不足。若重试仍有错误类别，即使状态字段丢失也能判定重试失败。此项不影响两项 CSV 测试的判定。更多对照见[归档测试](acceptance_test.go)。

默认 Trace 不含模型输入，因此 `instruction` 检查给出 `insufficient_evidence`。指定 `-out` 后，归档还包含合成任务、最终示例源码与测试报告，分享前应检查其内容。

## 用百炼上的 DeepSeek 实跑

`-live` 显式启用一次计费运行。模型为 `deepseek-v4.1-flash-1214`，通过百炼北京地域的 [Chat Completions 接口](https://help.aliyun.com/zh/model-studio/deepseek-api)接入。准备该地域有权限的 `DASHSCOPE_API_KEY` 环境变量和本地 Docker 服务。默认的 `go test ./...` 和示例命令都不会请求模型。

```sh
docker pull golang:1.25-alpine
REINS_TEST_DOCKER=1 go test -count=1 -run '^TestIsolatedFixture$' ./examples/coding
REINS_TEST_DOCKER=1 go test -count=1 -v -run '^TestIsolatedCache$' ./examples/coding
go run ./examples/coding -live -out "$(mktemp -d)"
```

应用只向模型提供合成任务、工具说明和示例项目的工具结果。模型只能查询两个 Go 文件、替换 `parser.go` 和执行固定测试命令。模型生成的代码和独立测试都在无网络、非 root、限制资源的临时容器中运行。容器只读挂载项目，写入临时文件系统，不传入模型密钥。容器启动失败时不会改用宿主机执行模型代码。

首次请求前，应用在同一隔离配置下验证 Docker 服务、本地镜像、工具链和项目挂载。预检失败时不发送模型请求。运行中如果测试环境失效，应用停止继续请求模型。编译错误、候选程序启动失败和测试断言失败则分别反馈，允许模型继续修复。

一次运行最多 8 步，整个命令有 5 分钟的上下文期限。实际步骤和用量取决于模型。运行正常结束且两项独立测试均通过时命令成功退出。单次通过只表明该模型在这次任务中生成了符合两项测试的修复。

### Docker 编译缓存

`-live` 首次使用本地镜像时，在独立容器里编译内嵌的原始公开项目和 `encoding/csv`，把编译缓存归档到 `os.UserCacheDir()/reins/coding/`。本机测试约占 51 MiB。缓存名包含构建配置版本和本地镜像 ID，该 ID 对应具体工具链与架构。缓存不可用时仍在容器内冷编译。普通离线示例不使用 Docker，也不写此缓存。

每次公开测试和独立验收都启动新容器，只读挂载归档，解包到本次独占的 tmpfs。模型生成的代码、兼容性测试和测试执行后的缓存都不会写入该归档。保留 `-count=1`，每次重新执行测试。上面的 `TestIsolatedCache` 在测试临时目录中分别验证正确修复和回归修复，不需要模型密钥。
