# Coding Agent 历史缺陷任务

每道题从 Reins 的真实修复提交提取。可在宿主机复验可信的历史对照，或让 Agent 使用文件工具修改历史快照，再在 Docker 中运行测试。预设模型使用已知答案，结果只验证执行和评测流程。[百炼实测](#用百炼运行真实模型)由模型根据题面和工具反馈自行修复。

## 长日志修复基线

显式指定 `"suite": "long-log-v1"` 时只运行 `eval-snapshot-long-log`。它沿用 [eval-snapshot-isolation](testdata/eval-snapshot-isolation/task.json) 的父版本、参考修复、回归补丁和独立检查，单独比较，避免把一个历史缺陷统计两次。省略 `suite` 保留原三题、套件版本和旧归档语义。

每个样本在自己的快照中加入[固定的只读日志](long_log.go)。预设模型先用 `read_file` 读取 401 行，在读取源码后仍需找到第 201 行的错误才能发起编辑。前后各 200 行是合成的正常请求。沿用原五个工具、每题 20 步、5 分钟、串行一轮。两份预设修复都应正常回答并通过最终公开测试，只有不完整修复应在 `TestBenchmarkSnapshot` 命中 `snapshot mismatch`。

在仓库根目录复验。第一条只在宿主机执行受信任的预设修复，需要本地 Git 历史。第二条另需 Docker 和已有的 `golang:1.25-alpine` 镜像。

```sh
REINS_TEST_HISTORY=1 go test -count=1 -v -run '^Test(Historical)?LongLog$' ./benchmarks/coding
REINS_TEST_DOCKER=1 go test -count=1 -v -run '^TestDockerLongLog$' ./benchmarks/coding
```

[窗口对照](window_test.go)用同一预设修复分别保留完整请求、仅保留日志首尾、按行保留首尾和中间错误。默认跑最小夹具。运行 `REINS_TEST_HISTORY=1 go test -count=1 -v -run '^TestLongLogWindow$' ./benchmarks/coding` 可同时复验固定历史，换成 `REINS_TEST_DOCKER=1` 使用容器。测试核对每次实际交给模型的请求和最终验收。首次读到日志时保留全文，此后只对 `incident.log` 使用软窗口。丢失诊断的对照组在编辑前停止，不能用它的较低字节总数说明效率提升。

用下面的归档命令时，将配置分别换成 [long-log-reference.json](configs/long-log-reference.json) 和 [long-log-regression.json](configs/long-log-regression.json)。预期仅有一个配对，`acceptance_tests=pass->fail`。预设模型的行为只验证工具、上下文和验收流程。

## v0.4.0 离线对照

在仓库根目录执行。先确认本机有 [M0 清单](baselines/v04-long-log/README.md)中的 Git 历史和 Docker 镜像，并允许本机回环端口。脚本只使用本地源码和已有镜像。只在信任当前工作区和两个 SDK 提交时运行。

```sh
out=$(mktemp -d)
bash scripts/check-v04-baseline.sh --matrix "$out/round-1" 30dadb2
```

[脚本](../../scripts/check-v04-baseline.sh)用同一份工作区基准分别构建 v0.3.0 和指定候选提交，默认候选为 HEAD。先校验两个基准指纹和 13 项共同检查，包括等额预算边界和不完整修复反例。然后按 [A 至 E](../../docs/v0.4.0-plan.md#m42-同条件对照) 逐组运行 [CSV 追问](../../examples/coding/matrix_test.go)，全部通过再运行 [Docker 修复题](matrix_test.go)。省略 `--matrix` 和输出目录时只做共同检查。下一轮换用新目录，在目录参数后加 `--reverse` 可按 E 至 A 运行。

两种模型分开比较。预设模型沿用 M0 的无计量配置。[本机模拟服务](matrix/http.go)按实际收到的 Chat Completions 请求决策，每次成功响应固定上报 8 个输入和 2 个输出 Token。每次 Run 上限 100，整批不限。仅在 `batch-paused-run` 上模拟模型在通过后继续测试，最多共测四次，收到第 3 次后的提示就回答。该决策用于验证提示送达及工具调用变化，无法衡量真实模型收益。

每次使用新目录，已存在的路径会被拒绝。`environment.txt` 保存 SDK 提交、基准指纹、Go 版本和镜像 ID。每个 JSON 文件保存一个 `batch.Archive`、批次墙钟纳秒数和按 Run ID 关联的诊断，省略原始输入、工具正文及私有验收证据。失败时保留已写出的批次。只在全部通过后汇总，禁止混入其他轮次的文件。

## 运行和归档实验

在仓库根目录执行。需要本地 Git 历史、Docker 和已有的 `golang:1.25-alpine` 镜像。两份配置都用预设模型，无需密钥。每次运行创建新的批次 ID，输出文件必须是新路径。

```sh
out=$(mktemp -d)
go build -o "$out/codingbench" ./cmd/codingbench
"$out/codingbench" run -config benchmarks/coding/configs/reference.json -out "$out/base.json"
"$out/codingbench" run -config benchmarks/coding/configs/regression.json -out "$out/candidate.json"
"$out/codingbench" summary "$out/candidate.json"
"$out/codingbench" compare "$out/base.json" "$out/candidate.json"
```

预期两批各有 3 个可判定的样本。参考修复全部通过，不完整修复全部失败。比较按基线到候选的顺序输出三行 `change=regressed acceptance_tests=pass->fail`，汇总中 `pairs=3`、`regressed=3`、`inconclusive=0`。

### 用百炼运行真实模型

需要与上面相同的本地 Git 历史、Docker 和镜像。先构建命令行工具，再通过环境变量设置 `DASHSCOPE_BASE_URL` 和 `DASHSCOPE_API_KEY`。地址使用可信的百炼工作空间 OpenAI 兼容地址，保留末尾的 `/compatible-mode/v1`。请勿把密钥写入配置、命令行参数或版本库。

```sh
out=$(mktemp -d)
go build -o "$out/codingbench" ./cmd/codingbench
# Set the endpoint, credentials and an approved token threshold first.
"$out/codingbench" run -live -max-tokens "${MAX_TOKENS:?set a batch token threshold}" -config benchmarks/coding/configs/deepseek.json -out "$out/live.json"
"$out/codingbench" summary "$out/live.json"
```

**实测可能产生费用。** `model` 配置现在要求同时指定 `-live` 和 `-max-tokens N`，且 `parallelism` 为 1。预设模型禁用这两个选项。题面、[系统提示](live.go)、工具定义和工具反馈会发给模型，包括模型读取的历史源码和公开测试诊断。请先确认可以发送这些内容。模型看不到参考答案、回归补丁或独立验收结果。Git 和 Docker 子进程不会继承上述密钥和地址。

[真实模型配置](configs/deepseek.json)默认串行一轮。每题最多 20 步、5 分钟，三题合计最多 60 次模型调用，适配器不自动重试。实际 Token 用量取决于各轮上下文和生成内容，步数限制无法保证费用上限。模型请求失败时保留未知结论，有 HTTP 状态时显示状态码。重跑会新建批次，离线查看和比较无需密钥。

### 整批用量预算

`N` 是正整数，覆盖所有轮次、题目和尝试的输入加输出 Token。**单次请求可能跨过阈值**，因为收到回复后才知道用量。需要严格控制费用时，先核对服务端额度和停用设置。

- 启动前向 stderr 打印样本数和最多决策数。若 [baselines](baselines) 中有同模型、提示版本、题集、轮次、并发、步数和时限的完整历史记录，会显示其用量，高于阈值时提醒可能提前结束。缺少可用记录时显示 `historical_tokens=unknown`。
- 每次调用返回后向 stderr 打印累计小计和完整性，达到 80% 时提醒一次。失败尝试也计入。达到阈值记录 `budget_exhausted`，用量缺失、负数或溢出记录 `usage_unknown`。两者都会阻止下一次模型请求。
- 触发阈值的回复仍然有效。该步工具执行完后，若还需要决策，运行以 `context_canceled` 停止，结论为未知。已正常回答或耗尽步数时仍复测最终文件，步数耗尽仍判失败。剩余样本保留为 `not_started`。中断时先保存部分归档再返回非零，最后一题正常完成且刚好用完预算时返回成功。
- 归档的 `budget` 保存阈值、两个方向的累计小计和完整性。`diagnostics` 记录预警步骤和预算事件。用 `summary` 查看，`-json` 仍只输出 SDK 统计。预算进入套件版本，比较时必须一致。

### 单次运行预算

可在 `model` 配置中显式加入正整数 `maxRunTokens`。省略时保留原行为。整批阈值仍需用 `-max-tokens` 指定。单题阈值与整批阈值分别依据已发生的尝试计量。单题先达限且仍需决策时，保留这一步的工具结果，`completed` 判失败，继续独立复测最终文件，下一题使用新的单题额度。已正常答完的任务照常验收。若整批阈值也触发或用量不可信，沿用[整批中断规则](#整批用量预算)。

单次阈值写入 `SuiteRevision` 的 `/run-tokens=` 部分，不同阈值拒绝比较。当前 SDK 的 `Variant` 以 `-sdk-limit` 结尾。[双版本脚本](../../scripts/check-v04-baseline.sh)编译旧版 SDK 时使用 `reins_v03` 构建标签和[应用侧计量](run_tokens_v03.go)，对应 `-app-limit`。旧版 Trace 保留 `context_canceled`，在元数据 `codingbench.stop` 标注应用停止原因。两侧仅对相同预算和验收规则下的任务结果做比较。默认归档可跨版本只读比较，带私有输入的归档请用匹配 SDK 读取。

```sh
go test -count=1 -run '^TestRunToken(Threshold|Configuration)$' ./benchmarks/coding
```

上面的测试只访问本机 HTTP 接收端。两题串行，每次请求消耗 5，整批限额 30。单题限额设为 5 和 10 时，分别收到 2 次和 4 次请求，整批已用 10 和 20。两次实验中公开与独立检查均通过，两题都因未获得最终答复判失败。

### 首次真实模型基线

2026-12-30 在百炼北京工作空间用 `deepseek-v4.1-flash-1017` 实跑一轮，使用 [`coding-v1` 系统提示](live.go)和上面的串行配置。每题都从缺陷父版本开始，Docker 镜像为 `golang:1.25-alpine`。三题均有结论，**通过 2/3，公开测试和独立验收各通过 3/3**。这是固定任务的一次观测，不能估计多次运行的稳定性。

| 用例 | 任务结论 | 停止原因 | 步数 | 工具启动 | 输入 Token | 输出 Token |
| --- | --- | --- | ---: | ---: | ---: | ---: |
| `batch-paused-run` | 失败 | `step_limit` | 20 | 29 | 290,720 | 13,482 |
| `csv-acceptance-order` | 通过 | `completed` | 19 | 28 | 274,648 | 14,071 |
| `eval-snapshot-isolation` | 通过 | `completed` | 13 | 21 | 96,690 | 12,954 |
| 总计 | 2/3 | | 52 | 78 | 662,058 | 40,507 |

首题最后一次编辑在第 14 步。第 16 至 19 步各成功运行一次 `run_tests`，第 20 步读取文件，随后耗尽步数。最终代码通过了两套测试，但 Agent 没有正常结束，按预先固定的 `completed` 必选检查判失败。原始 Trace 和 6 份测试证据已离线重评，9 项检查与首次结果一致。

52 次请求用量均完整，接口报告输入和输出合计 **702,565 Token**，包含多次发送的历史上下文。此数用于估算复跑规模，实际计费和额度抵扣以服务端记录为准。复跑前请核对配额与费用限制。

[固定归档](baselines/deepseek-v4.1-flash-1017.json)只保留配置和批次报告，可直接离线查看。它没有整批 Token 预算，供估算规模使用。比较新策略时需取得相同预算的对照。日常测试[读取固定归档](baseline_test.go)，不会重跑或覆盖基线。

```sh
base=benchmarks/coding/baselines/deepseek-v4.1-flash-1017.json
go run ./cmd/codingbench summary "$base"
```

后续的[执行效率实验设计](efficiency.md)说明如何控制整批用量、验证完成提示，并在相同预算下比较两版策略。

### 实验配置

复制[参考修复](configs/reference.json)、[不完整修复](configs/regression.json)或[真实模型](configs/deepseek.json)的 JSON 文件即可调整实验。`scripted` 和 `model` 必须二选一，`suite`、`prompt`、`readStrategy` 和 `maxRunTokens` 可选，其余四个字段均必填。未知字段、重复设置、空值和非正预算在准备工作区前会被拒绝。

| 字段 | 示例 | 含义 |
| --- | --- | --- |
| `scripted` | `"reference"` | 预设答案，支持 `reference`、`regression`。对应批次的 `Variant` 带 `scripted-` 前缀 |
| `model` | `"deepseek-v4.1-flash-1017"` | 百炼模型编码。`Variant` 记录百炼、模型编码和提示版本 |
| `prompt` | `"coding-finish-v1"` | 仅用于 `model`。省略时沿用 `coding-v1`，也可显式指定该版本 |
| `readStrategy` | `"search-v1"` | 仅用于 `model`。省略时沿用原读取建议，启用时在 `Variant` 后追加 `-search-v1` |
| `repeats` | `1` | 整套任务的总轮数 |
| `parallelism` | `2` | 同一轮最多并发的样本数 |
| `maxRunTokens` | `100` | 可选，仅用于 `model`。单次运行的输入加输出 Token 阈值，示例仅用于本地测试 |
| `maxSteps` | `20` | 单次 Agent 运行的步数上限 |
| `timeout` | `"5m"` | 每样本从准备到评测的时限，使用 Go 时长格式 |

### 完成提示

[对照配置](configs/deepseek.json)使用原始系统提示。[实验配置](configs/deepseek-finish.json)只增加 `"prompt": "coding-finish-v1"`。每次请求在系统提示副本中追加[剩余步数和公开验证状态](finish.go)，不写进对话历史。两组使用相同的步数、时限和整批预算时可以离线比较。

只有修改后的当前版本通过整包公开测试，才建议模型直接总结。后续编辑或未通过的测试会撤销该建议，单测通过不能恢复它。最后一次决策会提醒模型调用工具后没有下一次回答机会，要求说明实际进度和未验证项。模型仍可继续调用工具，步数耗尽照常判失败。完成提示不缓存测试，也不替代最终复测。离线复现方法见[执行效率实验](efficiency.md#p032--让模型及时结束)。

### 搜索与按行读取

[搜索配置](configs/deepseek-search.json)只替换[系统提示](live.go)中有关读取的建议。遇到陌生代码时，先用 `search` 搜索具体符号，再根据匹配行向 `read_file` 提供 `start_line` 和 `end_line`。已有信息足够时复用结果，必要时再扩大范围。模型仍可直接读取文件，所有历史和工具结果保持完整。

可将 `"readStrategy": "search-v1"` 加到[完成提示配置](configs/deepseek-finish.json)中。比较读取策略时，两侧保持相同的 `prompt`、模型、步数、时间和用量预算。搜索可能多一次请求，需同时查看输入、输出和修复结果，详见[离线对照](efficiency.md#p033--按观测结果减少输入)。

### 离线读取和比较

- `summary` 和 `compare` 仅需可执行文件和归档，无需项目目录、Git、Docker 或模型。三个子命令都可加 `-json` 输出 [`batch.Summary` 或 `batch.Comparison`](../../docs/batch.md#跨轮统计比较)，例如 `"$out/codingbench" compare -json "$out/base.json" "$out/candidate.json"`。选项放在位置参数前。
- `summary` 区分计划数、可判定数、通过、失败和未知。`compare` 检查批次 ID、Run ID、轮数、套件版本和用例计划，拒绝比较不同的模型、并发度、步数、时限、单次或整批预算。配对通过率只计两边都可判定的样本，零配对时 JSON 比率为 `null`。
- 文本 `compare` 按轮次和题目列出双方状态、Run ID、检查变化。未启动时保留空 Run ID。共同通过才比较调用量，每个指标单独配对。输入和输出 Token 分别要求该方向两侧完整。`repeat_calls` 为同版本同范围重读次数加重复测试次数，两侧均须有完整计数。
- 每个 `metric` 行给出配对数、两侧总量、候选减基线的差值和相对基线的降幅。零配对时总量、差值和降幅均为 `unknown`。基线为零时只省去降幅。覆盖数和整批墙钟时间单列。用 `summary` 查含失败与中断的整批实际消耗，避免将少跑任务误判为节省。
- `run` 在任务失败时仍返回成功。发生中断、样本异常、未知结论或检查出错时，尽量先保存有效的部分批次，再以非零状态退出。查看 `status`、`error_stage` 和各项检查定位原因。配置、归档或比较无效时命令也返回非零。离线查看和比较允许存在回归或未知结论。

### 归档内容

[归档](archive.go)为单个 JSON 文件，包含 `version`、`config` 和 [`batch`](../../docs/batch.md#多轮归档)。它保存完整样本计划、执行状态、Run ID、停止原因、出错阶段和已有报告。先写入同目录私有临时文件，再用硬链接发布，要求输出文件系统支持硬链接。不会覆盖已有文件。

新归档的 `diagnostics` 按 Run ID 保存轮次、用例 ID 和[工具计数](diagnostics.go)。文本摘要显示这些计数，旧档缺少整份可选诊断或 `reads` 时省略对应指标。一旦提供诊断，工作区版本、重复测试次数和两项读取字节数都必须显式给出，缺失、重复或 `null` 均拒绝。每次实际编辑递增工作区版本。首次在已修改的版本上完整通过公开测试时记录步骤和距结束的步数，后续修改保留这次历史观测。同版本同范围通过后再测计入重复，指定单测与整包分开计数，最终独立复测不计入。

`wallNS` 是从进入运行器到整批返回的墙钟纳秒，含任务准备、验收和清理，不含归档写盘。`requests` 按实际到达模型适配器的调用累计，分别对准备前和所有提示生效后的 SDK Request 做 JSON 序列化，记录两侧字节总量和内容有变化的请求次数。未发出的准备结果不计入。字节数与 HTTP 报文大小、Token 用量分别解读。旧档没有这些字段时保持未知。编程题当前无快照工具，快照恢复由 [CSV 追问](../../examples/coding/README.md#新旧版本追问基线)单独计数。

读取量按 `read_file` 实际返回的字节计算，同一文件版本上之前读过的行再次返回时计入重复字节。`reads` 中的 `calls` 统计成功读取，含空文件。`rereads` 统计与此前读取有行重叠的调用，每次最多计一次。其中与此前某一次实际返回的非空行区间完全相同的计入 `exactRereads`。修改文件后仅清除该文件的区间记录。文件名和行号只在内存中使用。

默认省略题面、Trace、外部证据和错误原文。需要排查时给 `run` 加 `-inputs`，按 Run ID 另外在同一文件的 `inputs` 中保留已取得的 `eval.Input`，含题面、默认采集范围内的 Trace 和原始测试报告。**这可能包含工作空间主机名、隐藏验收内容和源码片段，请勿提交或公开分享。** 离线命令验证输入归属，按已保存的报告统计，不重新调用模型、工具或检查函数。

## 用 Agent 比较两批修复

在仓库根目录执行以下命令。需要本地 Git 历史、Docker 和 `golang:1.25-alpine` 镜像，无需模型密钥。

```sh
REINS_TEST_DOCKER=1 go test -count=1 -timeout=12m -v -run '^TestDockerCodingBatch$' ./benchmarks/coding
```

[批量验收](runner_docker_test.go)分别以参考修复和不完整修复作为[预设模型](scripted.go)的答案。每个样本从有缺陷的父版本开始。准备阶段在独立临时副本中读取参考修复或应用回归补丁，生成编辑计划后删除副本。模型通过 `read_file` 核对原文，用 `edit_file` 修改工作区，再调用 `run_tests`。两批各跑三题，每批最多两个样本同时执行。每次运行另起两个容器复测最终代码，共使用 18 个容器。

| 批次 | 正常结束 | 最终公开测试通过 | 独立验收通过 | 任务通过 |
| --- | ---: | ---: | ---: | ---: |
| `reference` | 3/3 | 3/3 | 3/3 | 3/3 |
| `regression` | 3/3 | 3/3 | 0/3 | 0/3 |

命令成功表示 `batch.Compare` 在三道题上都定位到 `acceptance_tests` 回归，且每个失败都命中预期断言。用例只改变预设修复。公开测试报告和独立验收报告都在 Agent 结束后生成，模型自己的测试反馈和最终答复不能代替这两份证据。

### 运行约定

- [codingRunner](runner.go) 读取仓库内的任务集，调用 [batch.Run](../../docs/batch.md)。每个样本重新创建工作区、模型和 Agent。模型工厂可按题目 ID 选择模型，开启并发时需支持并发调用。运行时只向 Agent 提供系统提示、题面和五个工具。
- 默认每题最多 20 步，准备、运行、收集和评测合计限时 5 分钟。默认串行一轮，`batch.Options` 控制轮次和并发。步数和超时进入 `Suite.Revision`。固定题面、工具、沙箱或判定规则改变时手动更新套件版本。调用方用 `Variant` 区分模型与系统提示。
- 返回的 `batch.Result` 按轮次和任务顺序保留结果。三项必选检查都通过才算成功，任一失败则任务失败，其余情况为未知。模型或沙箱故障可在 `Samples[].Errors` 查看对应阶段，检查错误见 `Report.Errors`。采集第二份报告出错时保留已取得的第一份。
- [离线集成测试](runner_test.go)用模拟的 Git 和 Docker 命令验证多轮隔离、最终修改、步数耗尽、部分证据和故障后的继续调度。运行 `go test -count=1 -run '^TestCodingBatch' ./benchmarks/coding` 即可复验。

## 离线复验

在仓库根目录执行。需要 Go 1.22 或更高版本、Git，以及任务中指定的修复提交和父提交。无需切换分支、Docker 或模型凭证。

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

## 在 Docker 中运行

启动 Docker，准备好本地 `golang:1.25-alpine` 镜像和对应 Git 历史。在仓库根目录执行以下命令，验证上表的三组对照。每道题启动六个独立容器，CSV 题还会在容器里启动子进程运行 Go 测试。命令不会拉取镜像。

```sh
REINS_TEST_DOCKER=1 go test -count=1 -timeout=12m -v -run '^TestDockerHistoricalTasks$' ./benchmarks/coding
```

[沙箱](sandbox.go)为每次调用导出新的项目副本。公开测试只看到当前工作区。[独立验收](acceptance.go)在另一个副本安装检查和必要补丁，运行指定验收测试。测试返回后删除副本。只有可信历史复验可以在宿主机运行 Go 测试，Docker 出错时不会回退到宿主机。

- 容器禁用网络，以非特权用户运行。根文件系统和项目挂载只读，临时文件与 Go 缓存写入 512 MiB 的私有内存文件系统。每次最多使用 2 个 CPU、1 GiB 内存和 256 个进程。
- Go 测试超时 2 分钟，容器内命令限时 150 秒，客户端限时 165 秒。取消或输出超限时，根据本次调用的容器 ID 清理容器。测试报告上限 2 MiB。
- [报告解析](testreport.go)核对目标包、退出码和指定测试的执行事件。通过、断言或进程失败、编译失败、指定测试未运行分别保留为 `pass`、`fail`、`build_failed`、`not_run`。无法启动容器、超出沙箱限制或报告损坏时返回错误。原始报告供应用验收使用。

## 离线判定

[三项必选检查](checks.go)分别核对执行记录和两份测试报告。公开测试与独立验收的证据按 Run ID 关联，分别保存实际退出码和原始 `go test -json` 输出。只对本题的目标包、指定测试名和相应证据进行判定。当前三题都使用 Reins 的 Go 模块路径。

| 检查 | 通过 | 失败 | 证据不足 |
| --- | --- | --- | --- |
| `completed` | Agent 正常答复 | 步数耗尽 | 模型错误、取消或没有终态 |
| `public_tests` | 目标包和指定公开测试通过 | 编译或测试失败 | 缺少公开报告、指定测试未执行或跳过 |
| `acceptance_tests` | 目标包和指定验收测试通过 | 编译或测试失败 | 缺少独立报告、指定测试未执行或跳过 |

已保存的报告损坏、退出码缺失或与命令结果冲突时产生检查错误。报告理由只记录简短结论。需要离线重评时保留完整的 `eval.Input`，其中含题面和可能带源码的测试输出。参见 [JSON 往返和异常证据测试](checks_test.go)。

## 任务清单

| 任务与来源 | 独立验收 | 不完整修复遗漏了什么 |
| --- | --- | --- |
| [评测快照隔离](testdata/eval-snapshot-isolation/prompt.md) · `d650177` | 回调通过闭包改写原始输入，再核对后续检查、预算与汇总 | 只复制 Trace，证据和用例元数据仍会变化 |
| [CSV 验收顺序](testdata/csv-acceptance-order/prompt.md) · `85cf360` | 用真实 Go 测试生成报告，再调整诊断项的位置或移除必选项，核对命令是否正确识别回归 | 只修复测试进程退出码的处理，命令最终判定仍依赖顺序 |
| [批量执行误收暂停记录](testdata/batch-paused-run/prompt.md) · `80d6e2a` | 核对采集、评测、清理、并发调度与导出，保留快照供单独评测 | 只检查暂停状态，漏掉仅有暂停原因的记录 |

CSV 原版没有后来新增的判定函数。[验收补丁](testdata/csv-acceptance-order/acceptance/reorder.patch)仅在临时副本的评测器返回报告前改变结果排列或移除一项。[验收测试](testdata/csv-acceptance-order/acceptance/order_test.go)通过已有命令入口验证结果，允许不同的修复写法。

## 从任务到独立工作区

[任务加载器](task.go)按目录名读取整套任务。加载阶段检查清单、题面、对照补丁和验收文件，不访问 Git。任一题无效时返回带任务 ID 的错误，避免只跑剩下几题。

[工作区](workspace.go)用 `git archive` 从修复前的提交读取清单指定的文件。每个样本独占一份内存副本，文件名使用项目相对路径。当前三个项目只需 UTF-8 文本，每个文件上限 1 MiB。符号链接、硬链接、重复文件、越界路径和 Git 元数据路径会使准备失败。

复验时，每组从内存导出到新的临时目录，使用后删除。一次导出看不到其他副本安装的验收文件，也不会随之后的编辑变化。运行历史测试只使用可信代码，临时目录本身不提供进程隔离。

## 文件和测试工具

每个样本创建自己的工作区。在包内用 `ctx, abort := context.WithCancelCause(parent)` 为本次 Run 创建上下文，结束时调用 `abort(nil)` 释放资源。将 `w.tools(spec.PublicTest, abort)...` 传给 `reins.New`，用同一个 `ctx` 调用 Agent。只需文件操作时也可单独注册 `w.fileTools()...`。这些[工具](tools.go)串行执行，路径按快照中的名称精确匹配，统一使用 `/` 分隔。

| 工具 | 调用示例 | 行为 |
| --- | --- | --- |
| `list_files` | `{"path":"eval"}` | 递归列出目录下的文件，按相对路径排序。省略路径或传 `.` 从项目根开始 |
| `search` | `{"query":"func Evaluate","path":"eval"}` | 按文件名和行号返回区分大小写的单行字面匹配。范围可为文件、目录或默认的整个快照 |
| `read_file` | `{"path":"eval/eval.go","start_line":1,"end_line":8}` | 行号从 1 开始，包含两端，保留原始换行。未指定的起点和终点分别取文件首尾 |
| `edit_file` | `{"path":"eval/eval.go","old_text":"package eval","new_text":"// probe\npackage eval"}` | 仅替换唯一匹配的非空原文。新文本可为空。未命中、命中多处或参数无效时不修改文件 |
| `run_tests` | `{}` 或 `{"test":"TestIndependentVerdicts"}` | 在 Docker 中执行目标包全部公开测试或一个精确命名的顶层测试。不能传入命令、路径、正则或验收选项 |

只允许编辑目标包直属的已有非测试 Go 源文件。其他包、公开测试、子目录中的样例数据和配置只读。文件列表和读取结果超过 32 KiB 时提示缩小范围，搜索结果超限时标明截断。

编译或断言失败时，模型可读取最多 4 KiB 诊断并继续修改。单测未命中或被跳过时，工具提示重新选择。Docker 故障或报告损坏会中止本次 Run，调用方通过 `context.Cause(ctx)` 查看原因。最终验收应重新执行完整公开测试和独立检查，不能用模型选跑的结果代替。

运行[工具测试](tools_test.go)。第二条命令使用预设模型在三个历史快照上依次列出、读取、编辑和搜索文件，核对导出内容，再从同一任务重新准备干净的工作区。它不执行修改后的代码。

```sh
go test -count=1 -run '^TestFileTool' ./benchmarks/coding
REINS_TEST_HISTORY=1 go test -count=1 -v -run '^TestHistoricalFileTools$' ./benchmarks/coding
```

以下[预设模型测试](run_tests_test.go)在小型 Go 项目中先修复编译错误，再根据单测诊断修复逻辑，最后重跑全部公开测试。[取消测试](sandbox_test.go)确认运行中的容器会被移除。两项均需要本地 Docker 镜像，无需历史提交。

```sh
REINS_TEST_DOCKER=1 go test -count=1 -v -run '^TestDocker(RunTests|LiveCancellation)$' ./benchmarks/coding
```

## 如何提取一题

在 `testdata/<任务 ID>/` 下提供四部分。目录名是稳定的任务 ID。

- `prompt.md` 用 Issue 描述现象、约束和公开测试命令。只向 Agent 提供这段需求和原始项目快照。
- [task.json 示例](testdata/eval-snapshot-isolation/task.json)固定修复提交 `fix`。用 `git archive` 从其父版本导出 `go.mod` 和 `paths` 指定的源码与依赖。参考组只从修复提交取目标包内的 `referenceFiles`，保留原测试。无需保存重复源码或按参考补丁比对答案。
- `regression.patch` 提供一个能通过公开测试的部分修复。补丁路径相对快照根目录，使用 `git diff -U0` 生成。
- `acceptance/` 的 `*_test.go` 安装到目标包，必要的 `.patch` 只在验收阶段应用。用父版本已有的接口测试可观察行为，`acceptanceTest` 和 `failure` 分别指定顶层测试名和预期失败断言片段。

任务清单、Git 历史、对照补丁和独立验收都留在项目快照外。历史修复只证明任务有已知可行解。模型、工具和预算将在实际运行实验时单独固定。

## 逐步准备消息的离线对照

运行 [TestDockerContextWindow](context_docker_test.go) 需要本地 Git 历史和上面的 Docker 镜像。两组都用预设参考修复、原五个工具、每题 20 步和 5 分钟上限，一轮三题，批次并发上限 2。只改变每步传入的消息，候选保留题面和最近一对工具请求与结果。该脚本每步只请求一个工具，通用策略需保留整批配对。

```sh
REINS_TEST_DOCKER=1 go test -count=1 -timeout=12m -v -run '^TestDockerContextWindow$' ./benchmarks/coding
```

v0.3.0 开发期的一次本地观测如下。用时来自 Run 的起止时间，不含独立复测。调用数和工具启动数两侧相同。

| 历史任务 | 完整 / 窗口 | 模型调用 | 工具启动 | 完整用时 | 窗口用时 |
| --- | --- | ---: | ---: | ---: | ---: |
| batch-paused-run | 通过 / 通过 | 6 | 5 | 6.35 s | 5.80 s |
| csv-acceptance-order | 通过 / 通过 | 6 | 5 | 11.12 s | 10.68 s |
| eval-snapshot-isolation | 通过 / 通过 | 4 | 3 | 5.05 s | 4.89 s |

两组分别覆盖 3/3，未知 0，配对 3/3，通过率均为 100%。各 16 次模型调用、13 次工具启动。累计 SDK 请求 JSON 为 303,519 和 124,356 字节。脚本只查看最后一次工具结果，未报告 Token，输入和输出用量的有效配对均为 0。这一轮不能推断实际 Token、速度或真实模型的修复质量。需要追问旧版本时，见[丢失旧信息的反例](../../context_window_test.go)。
