# Reins 代码审查与性能优化方案

> 本文保留审查时的原型数据，源码行号链接指向基线 `0a30eda`。P0 和 P1 的新旧版本对照见[实施结果](performance-results.md)。此后 SDK 已支持[流式预览](execution.md#流式输出)，示例应用也完成了[六种上下文策略的对照实验](context-compression.md)。第四批的延迟和用量目标仍是试验目标。

审查基线为 `0a30eda`，覆盖 Agent、Session、模型协议、Loop、Trace v1、Eval、OpenAI 适配器和 Coding 示例。所有优化实验均在临时副本或 Go 构建覆盖层中完成。本文和[离线基准](testdata/performance_test.go)随审查提交，SDK、示例和公开契约保持原状。

**先修正预算和兼容性检查的误判，再做进度反馈和容器预热。** 预编译示例首次显示进度的等待时间缩短到原来的 1/177，隔离验收耗时缩短到约 1/14。两个独立项目并行后，预编译离线命令的总耗时缩短 26%。未调用计费模型，无法从这些数据推断真实任务整体快 100 倍。

## 一、影响结果可信度的发现

下列反例均在基线副本上离线复现。行号对应审查基线。优先级按误判、费用和排障影响排列。

### 高优先级

1. **缺少调用明细的外部 Trace 可能被误判为符合预算。** [trace/summary.go 第 47–59 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/trace/summary.go#L47-L59) 在判断是否存在调用时忽略了仅余的回复证据和工具请求。[eval/checks.go 第 45–49 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/eval/checks.go#L45-L49) 随后根据该标记判断是否符合预算。向 `InputTokenLimit(0)` 传入已完成的 Trace v1，唯一一步仅留下 `ModelCall.Reply.State=complete` 和回复正文，或仅留下一个 ToolCall。两种输入都得到 `ModelCalls=0`、`InputComplete=true` 和 `pass`。保留成功的调用 ID、只删 Attempts 时则正确返回证据不足。建议统一判断“有调用证据”“确定未启动”和“明细缺失”。有回复或已请求工具却无用量时，预算应为 `insufficient_evidence`，避免推测 Attempt 次数。回归还要保留启动前取消、真正空步骤、已知零及部分已知小计超限的现有结果。

2. **CSV 验收漏掉 API 破坏。** [任务第 16 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/acceptance.go#L16)要求保留旧接口。[公开测试第 9–14 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/testdata/project/parser_test.go#L9-L14)和[独立测试第 5–10 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/testdata/compat_test.go#L5-L10)只验证两组返回值。把可用修复的签名改为 `ParseLine(line string, opts ...string)`，两项均通过，旧调用方的 `var _ func(string) ([]string, error) = ParseLine` 却编译失败。建议在独立测试内比较 `reflect.TypeOf(ParseLine)` 和原函数类型，确保这个可编译的回归能产出明确的 `TestCompatibility=fail`。保留原空行断言，并用普通行、空字段、转义引号作对照。测试程序无法编译时继续单列构建错误，避免伪造断言结果。

3. **Docker 故障会消耗无效模型请求。** [main.go 第 37–54 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/main.go#L37-L54)到 [acceptance.go 第 81–95 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/acceptance.go#L81-L95)在验证容器环境前已经启动模型。[tools.go 第 66–71 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/tools.go#L66-L71)把启动失败也反馈成 `Tests failed.`。在隔离模式把 PATH 指向空目录，假模型先要求跑测试，再收到空诊断并答复，累计调用两次，直到独立验收才返回找不到 Docker。建议在首次调用前检查 Docker 服务、指定本地镜像和必要挂载，预检失败时模型调用数为零。运行中区分环境、构建与断言错误，环境不可用时停止请求并给用户可操作的诊断。继续禁止回退到宿主机执行生成代码。

### 中优先级

| 位置与触发条件 | 实测行为 | 最小修正与回归断言 |
| --- | --- | --- |
| [generate.go 第 29–58 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/internal/loop/generate.go#L29-L58) 在模型返回超时、成功两次尝试后，`Capture(ModelInput)` 通过闭包复用原 Attempts 切片 | 状态已固定，但错误正文从旧切片重读。首条为 timeout 却显示未产生错误，成功条目反而保存了另一次请求的错误 | 在首次外部回调前固定尝试及其错误来源。只在启用错误采集时准备相应文本。回归应改写原切片，同时核对两次尝试的状态、用量和错误归属 |
| [chat.go 第 109–125 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/providers/openai/chat.go#L109-L125) 唯一答复有明确结束原因，但工具缺少函数名 | `length` 和 `tool_calls` 都被清空。整批正确地以 `invalid_response` 停止，启动工具数为零 | 保留可识别的失败原因并继续拒绝整批。对这两种原因分别断言 Trace 值、零执行、历史无无效回复。避免把损坏的 `stop` 变成可接受的空答复 |
| [openai.go 第 113–120 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/providers/openai/openai.go#L113-L120) 收到 302 和含非法转义的 Location | HTTP 客户端先解析 Location，返回含原始头值的错误。`errors.As` 无法取得约定的 `*HTTPError` | 在传输返回后、客户端解析跳转前处理无需使用的重定向头。测试一次请求、状态码 302、错误文本不含合成头值，保留现有超时和取消语义 |
| [model/tool.go 第 16–21 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/model/tool.go#L16-L21) 工具参数仅为 `{`，下一轮顺利恢复 | Trace 能序列化，但 `json.Marshal(result.Messages)` 和 `json.Marshal(session.History())` 均失败。当前只承诺内存续接，影响自管持久化的接入体验 | 先明确边界，提供可选的历史编解码示例，借用[采集快照的坏参数处理](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/internal/loop/capture.go#L44)。断言正常及损坏参数均能逐字节往返，追问不重放工具，保留 Trace v1 格式 |

## 二、用户实际等在哪里

### 从发出命令到看到结果

[示例入口第 74–77 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/main.go#L74-L77)等 `run` 返回才打印首行，其中已包括独立验收。屏幕上的 `duration` 来自 [Trace.Summary](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/trace/summary.go#L37)，只计一次 Run。基线两次 Run 的显示耗时之和中位数为 1.19 秒，整个预编译命令要 2.47 秒。用这一列评估用户总等待会漏掉约一半。

| 预编译命令 | 首行可见 | 完整退出 | 结果 |
| --- | ---: | ---: | --- |
| 当前串行 | 1,262 ms | 2,470 ms | 首行已是首个项目摘要 |
| 串行加进度 | 7.12 ms | 2,514 ms | 首次进度约快 177 倍，总耗时没有改善 |
| 加进度且两个项目并行 | 7.51 ms | 1,823 ms | 两个项目都验收完的等待缩短 26% |

按 README 直接运行 `go run ./examples/coding` 时，启动工具链也占时间。基线、加进度、加进度并行三组的首行中位数分别为 **1,299、112、104 ms**，完整退出分别为 **2,513、2,652、1,969 ms**。日常入口加进度的首行收益约 12 倍。以上为预热后数据。新编译二进制第一次启动时，基线和加进度各测一次，首行分别为 1,739 和 467 ms。两种入口的首行指标均不代表模型首字时间。

**建议先交付进度。** 在示例的 `RunOptions.Observe` 中订阅 `ModelStarting`、`ToolStarting` 和 `ToolFinished`，并在独立验收前后单独发进度。将短状态写到 stderr，stdout 保留按用例顺序排列的汇总。并行时各项目独占临时目录和输出缓冲区，以 Run ID 关联，每项结束后统一打印。观察回调同步执行，避免在回调中读历史、请求网络或写大文件。启动事件应显示“准备调用”，实际启动数依据 `StartedAt`。

建议用户能依次看到“准备请求模型 → 正在运行公开测试 → 正在独立验收 → 公开测试通过，空行兼容性失败”。最终同时显示总耗时、Run 耗时、验收耗时、首次失败的测试名和报告位置。默认隐藏正文及参数。保留两个预设用例的一过一败，明确第二个失败符合对照预期。

### 单次 Docker 验收

[project.go 第 58–68 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/project.go#L58-L68)每次启动新容器，编译缓存也随 tmpfs 一起销毁。仓库的 `TestIsolatedFixture` 连跑三次，分别为 4.87、4.81、4.77 秒。随后用固定的正确修复和独立测试交替对照，每次都是全新容器，计入启动、解包、测试及退出。

| 条件 | 三次墙钟时间 | 中位数 |
| --- | --- | ---: |
| 原样冷启动 | 5.01、4.82、4.95 秒 | 4.95 秒 |
| 复制只读预热缓存到本次 tmpfs | 0.38、0.34、0.36 秒 | 0.36 秒 |

单次省约 **4.59 秒**。另用错误修复跑预热组，公开测试通过、独立兼容性失败、退出码为 1。公开测试和独立验收各启动一个容器，完整任务的收益还需要按实际工具调用次数重测。

- 用相同镜像、架构和编译配置，在受信任的原始公开项目上执行 `go test -run '^$' -count=1 .` 和 `go build encoding/csv`，把 `GOCACHE` 打包。实验包约 51 MiB。制作成本和分发成本未计入单次耗时。建议在构建镜像时完成，避免每次预热。
- 以镜像摘要、架构和编译参数区分缓存。只读提供可信初始包，每次解到独占的 `/tmp/cache` 后执行原有 `go test -json -count=1 -timeout=5s .`。保留只读项目、无网络、非 root、资源上限及超时。模型代码运行后的缓存不得回写或在独立验收中复用。缓存缺失时在新容器内冷编译。
- 只在离线示例的两个独立项目间试并行。默认工具顺序、同一 Session 的互斥以及写入后的测试依赖均保持不变。并行运行下分别评估资源占用和超时率。

## 三、SDK 的性能上限

### 让调用方在序列化前选择采集项

[现有示例第 51–56 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/run_example_test.go#L51-L56)只想保存最终答复。[采集逻辑第 11–35 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/internal/loop/capture.go#L11-L35)会先将每轮输入和回复编码为 JSON、转成字符串，之后回调才有机会丢弃。默认关闭采集的调用方已经跳过这条路径。

实验使用两步 Run，第一步调用读取工具，第二步收到完整结果并返回 `done`。工具返回预先生成的字符串，不计读文件时间。基线沿用示例回调，原型在编码前只放行 `FinalOutput`，检查两步都完成、工具正文保留在消息中、最终答复采集成功、模型输入保持未采集。

| 工具结果 | 纯内存模型，每次 Run | 提速 | OpenAI 适配器加模拟响应，每次 Run | 提速 |
| --- | ---: | ---: | ---: | ---: |
| 1 KiB | 8.19 → 2.82 µs | 2.9 倍 | 17.29 → 11.47 µs | 1.5 倍 |
| 64 KiB | 61.32 → 2.96 µs | 20.7 倍 | 118.69 → 58.54 µs | 2.0 倍 |
| 1 MiB | 816.28 → 3.00 µs | **272 倍** | 1,539.83 → 736.37 µs | **2.1 倍** |

1 MiB 场景下，纯内存组每次累计分配从 2,119,627 降到 3,784 字节，适配器组从 3,183,685 降到 1,067,803 字节。内存模型可以直接读取相同的不可变字符串。[OpenAI 请求编码第 40–78 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/providers/openai/chat.go#L40-L78)仍要把消息写进请求体。两组绝对耗时都只省约 0.8 ms，尚未包含网络、推理和真实工具耗时。对等待数秒的用户，先优化容器和反馈更有价值。

建议在 `RunOptions` 提供可选的内容种类集合，启动时复制，在 `capture` 判断内容是否产生之后、构建文本之前筛选。未设置集合时沿用旧回调次数和顺序，显式空集合表示一项都不采集，未产生和未采集继续分开。禁用回调仍为默认值。保留坏参数快照、脱敏和外部引用测试。若向公开结构体追加字段，应提示使用带字段名的字面量。实验里的固定筛选只用来测上限。

### 长会话与离线评测

| 路径 | 基线实测 | 建议 |
| --- | --- | --- |
| [Session 第 76–82 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/session.go#L76-L82)每次拼接全部历史，[Loop 第 52–56 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/internal/loop/run.go#L52-L56)再拼本次消息，[Generate 第 20 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/internal/loop/generate.go#L20)再做隔离快照 | 50 轮累计 209 µs、0.70 MB，200 轮累计 2.32 ms、10.44 MB。先统计长度并多留一个用户消息位，200 轮实测降到 1.66 ms、5.65 MB | 可先预分配，累计分配少约 46%。完整历史逐轮送入模型时，总处理量仍随轮数近似平方增长。进一步引入可选上下文策略，保持原始历史、系统指令、当前要求、未决副作用和整批工具配对。默认仍传完整历史 |
| [Eval 第 118–128 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/eval/eval.go#L118-L128)与 [Trace.Clone 第 9–23 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/trace/clone.go#L9-L23)为检查创建独立快照 | 固定 20 步，1 项轻量检查为 7.35 µs、23,536 B，20 项为 127.80 µs、469,888 B | 单次绝对成本低，保留检查隔离。批量评测优先按独立用例限并发。[CSV 评测第 24–38 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/examples/coding/acceptance.go#L24-L38)两次解析同一份报告，可在应用层一次解析、分别判定，保留缺失与损坏两种结果 |

## 四、分批交付与验收

以下为建议目标。前两批只需现有接口，第三批中提前筛选及第四批交互增强需要单独审查公开 API。

| 次序 | 可独立交付的改动 | 验收条件 |
| --- | --- | --- |
| 1. 可信结果 | 回归测试先覆盖预算误判、签名变更、尝试记录的错误归属和适配器诊断，再修正对应行为 | 新反例先在旧版触发，再在新版通过。历史记录能离线重评，已确认的工具结果不丢失，取消后不启动新工具 |
| 2. 用户等待 | 先做环境预检、实时进度和分段计时。独立验证预热缓存和离线双项目并行 | 同机热启动预编译首条进度中位数 ≤12 ms，`go run` ≤150 ms。隔离验收中位数 ≤0.6 秒，预编译双项目总耗时 ≤2 秒。对照用例仍一过一败，环境不可用时零模型请求 |
| 3. SDK 开销 | 先做 Session 预分配，再加可选采集筛选 | 200 轮累计分配降低 ≥40%。1 MiB 仅采最终答复的内存基准 ≥100 倍，适配器本地基准 ≥1.5 倍。关闭采集和完整采集分别测量，普通小请求耗时回退控制在 5% 内 |
| 4. 真实交互 | 先记录服务请求等待、首个可见文本、结束、工具和验收各阶段，再评估流式返回和上下文裁剪 | 固定模型、相同任务、测试及预算，逐例交替对照。先跑至少 30 对估算典型收益，扩大样本后再看尾延迟。建议以首段可读文本中位时间减半、长会话输入 Token 降低 30% 为试验目标。单列失败、取消、额外重试与用量缺失，逐例复核质量回归 |

**流式输出的边界。** [基线适配器第 113–135 行](https://github.com/neobinary997/reins/blob/0a30eda4127f947aea382d2d76a8dbed7e65329d/providers/openai/openai.go#L113-L135)要读完整个响应后才返回。先用已有无正文事件展示进度。需要首字时，再让调用方显式订阅可撤销的文本预览，区分中间草稿与最终输出。正文不进入默认事件，并保留非流式能力。工具必须等完整回复通过整批校验后才能启动。断流或取消不能提交半条回复、重放写入或额外消耗 Step。

**怎样判断 100 倍。** 假设总时间中有一部分完全不受优化影响。即便其余工作瞬间完成，这部分只要超过 1%，整次任务就无法达到 100 倍。交付时分别报告首条进度、第一段可读文本、任务完成和独立验收，禁止把不同分母的倍数相乘。对真实模型尚无基线，先采样再确定总耗时承诺。

## 五、复现与验证范围

- 环境为 Apple M2 Max、darwin/arm64、Go 1.27.5，模块声明 Go 1.22。Docker 使用本地 `golang:1.25-alpine` 镜像，镜像 ID 前缀 `1ae0735f00da`，2 CPU、1 GiB 内存、512 MiB tmpfs。未测试其他机器、最低 Go 版本、真实服务、真实模型质量及账单。
- 基线 `go test -count=1 -coverprofile=… ./...`、`go vet ./...`、`go test -race -count=1 ./...` 均通过。Go 语句覆盖率汇总 83.8%，其中 Coding 包 59.0%。Docker 用例另跑三次，未并入覆盖率。额外反例在临时副本运行，不计入项目原有测试。
- 命令实验每组先预热一次，轮换执行顺序。预编译二进制每组 7 次，`go run` 每组 5 次。从创建进程前计时，合并 stdout 和 stderr，记录读到首行及进程退出时刻。核对退出码、两个项目各 4 步、5 次尝试、4 个工具请求及两种兼容性结论。并行原型直接写终端，仅用于计时，交付版需要避免交错输出。
- [独立基准](testdata/performance_test.go)每组使用 5 次 `ns/op` 和 `B/op` 的中位数。一次 Session 操作包含整段对话，一次 Eval 操作包含全部检查。HTTP 组使用进程内 `RoundTripper`，包含适配器编解码，未发出网络请求。小样本只报告中位数，不推断 P95。

在包含本文和配套基准的仓库根目录运行以下命令。第二次测量通过 Go 的 `-overlay` 只替换本次基准构建看到的两个文件，固定筛选仅适用于本实验。运行后临时目录内保留覆盖层文件。

```sh
go test -run '^$' -bench=. -benchmem -benchtime=200ms -count=5 -cpu=1 docs/testdata/performance_test.go

work=$(mktemp -d)
sed 's/if x.Capture == nil {/if x.Capture == nil || kind != trace.FinalOutput {/' \
  internal/loop/capture.go > "$work/filter.go"
awk '/^[[:space:]]*opts.History = nil$/ {
  print "n := 1"
  print "for _, turn := range s.turns { n += len(turn.Messages) }"
  print "opts.History = make([]Message, 0, n)"
  next
} { print }' session.go > "$work/prealloc.go"
printf '{"Replace":{"%s/internal/loop/capture.go":"%s/filter.go","%s/session.go":"%s/prealloc.go"}}\n' \
  "$PWD" "$work" "$PWD" "$work" > "$work/overlay.json"
go test -overlay="$work/overlay.json" -run '^$' -bench='Benchmark(Capture|Session)' \
  -benchmem -benchtime=200ms -count=5 -cpu=1 docs/testdata/performance_test.go
```
