# 导出到 OpenTelemetry Collector

适用于已有的终态 [Trace v1](../design.md#trace-v1)。应用决定何时发送，一次 Run 对应一个 OTLP/HTTP Protobuf 请求。实测 Go 1.26.0、1.27.5 和官方 Collector 镜像 `0.140.0`（本次 arm64 容器启动日志显示 `service.version=0.140.1`）。子模块依赖官方 OTLP 消息类型，根模块仍只依赖标准库。[安装集成模块](../releases/v0.3.0.md#安装发布版本) · [使用本地源码](../releases/v0.2.0.md#使用源码)

## 在应用中调用

导入 `github.com/neobinary997/reins/integrations/otel`，将已有的 `trace.Run` 传给导出器。下面的函数体返回导出错误，应用应单独保留执行结果和执行错误。

```go
exporter, err := otel.New(otel.Config{
    Endpoint:    "http://127.0.0.1:14318/v1/traces",
    ServiceName: "csv",
    Client:      &http.Client{Timeout: 5 * time.Second},
    Aliases:     map[string]string{"scripted": "fixture"},
})
if err != nil {
    return err
}
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
receipt, err := exporter.Export(ctx, run)
fmt.Println(receipt.TraceID, receipt.State, receipt.RejectedSpans, receipt.Diagnostics)
return err
```

使用独立上下文可导出已取消的 Run。审批暂停时先恢复到终态。地址必须包含完整的 `/v1/traces` 后缀，远端只允许 HTTPS，回环地址可使用 HTTP。显式指定的端口号须在 1 至 65535 之间。不接受 URL 中的凭证、查询参数、片段和路径遍历。默认客户端没有总时限，调用方负责指定期限。自定义传输层由调用方信任和维护。

## 本地验收

从仓库根目录开始。以下命令只使用预设模型和临时目录。首次需要下载 Go 依赖和 Docker 镜像。Collector 只写本地 debug 日志。

```sh
out=$(mktemp -d)
go run ./examples/coding -out "$out"
go run ./examples/coding -compare "$out"/experiments/compatible-*.json "$out"/experiments/regression-*.json
collector=$(docker run -d --rm -p 127.0.0.1:14318:4318 \
  -v "$PWD/integrations/testdata/collector.yaml:/etc/otelcol/config.yaml:ro" \
  otel/opentelemetry-collector:0.140.0)
export REINS_OTLP_ENDPOINT=http://127.0.0.1:14318/v1/traces
(
  cd integrations
  go mod download
  go run ./examples/csv -mode collector "$out"/experiments/*.json
)
docker logs "$collector" 2>&1 | grep -E 'Trace ID|Parent ID|Name +:|error.type|finish_reason'
docker stop "$collector"
unset REINS_OTLP_ENDPOINT
```

预期两次 `accepted`，每次 18 个 Span。核对 1 个 Run、4 个 Step、4 个 ModelCall、5 个 Attempt、4 个已启动的工具。第一步两次请求共用模型父级，第一次 timeout，第二次成功。末步结束原因为 stop。若端口被占用，改用其他本地端口并更新 URL。若连接失败，先看容器日志。另可在停服前设置 `REINS_CSV_RUN` 指向任一个 Run JSON，在子模块执行 `go test -count=1 -v -run TestCollectorCSV ./otel` 校验全部父链和时间，该测试会再发一次。

## 字段与历史兼容

- 只构造必要字段。名称默认使用稳定摘要，`Aliases` 只填审核过的名称映射。服务名和别名限 1 到 128 个 ASCII 字母、数字、点、下划线或连字符。摘要用于关联，不能保证低熵名称不可猜测。输入、回复、源码、工具参数与结果、错误原文、任意 Metadata 和 Artifact 均不透传，正文采集开关不影响导出。
- 非零 32 位十六进制 Run ID 按字节复用，大小写视为同一个 ID。其余用 SHA-256 前 16 字节。固定域为 `reins/otlp/v1`，后接各字段十进制 UTF-8 字节长度、冒号和原字节。历史 ID 的字段是 `run`、原 ID。Span 取前 8 字节，字段为小写 Trace ID、类型及从 1 开始的记录位置路径。根路径为空，步骤和模型用步骤位置，尝试和工具追加斜杠及本层位置。全零摘要末字节设为 1。向量见 [TestHistory](../../integrations/otel/contract_test.go)。
- v0.3.0 起支持 `preparation_error` 终态，导出已完成的步骤和失败的根 Span。首步前失败时只有根 Span。使用此停止原因需配套升级导出器，v0.2.0 的导出器会拒绝未知终态。
- 拒绝非终态、缺根时间、父子矛盾、重复记录和非法时间。缺少子记录序号时标示位置并诊断。缺起止时间时保留已有时间点为事件，完全无时间则在最近有时间的祖先上按路径记录计数和安全属性。降级的模型仍保留用量小计和完整性。工具仅在 StartedAt 非零时计为启动。若已知模型结束时间，工具请求和执行时间不得早于该时刻。仅凭工具即将启动的事件无法确认工具已执行。
- 采用 [GenAI 语义约定 v1.37.0](https://github.com/open-telemetry/semantic-conventions/blob/v1.37.0/docs/gen-ai/gen-ai-spans.md) 中的模型、工具名称和 Token 字段。只有逻辑模型 Span 报告完整方向的 `gen_ai.usage.input_tokens`、`gen_ai.usage.output_tokens`。包含失败尝试。零值保留，缺口和溢出仅记小计与完整性。根级 `reins.usage.*` 对照 [Summary](../../trace/summary.go)，不能与模型层相加。

## 处理回执

[OTLP](https://opentelemetry.io/docs/specs/otlp/) 的 HTTP 200 仍需解码。响应或其 `partial_success` 中存在无法识别的 Protobuf 字段时，返回 `Unknown` 和 `ErrResponse`，该样本不自动发送评分。单条请求限 4 MiB，响应限 1 MiB。不自动重试、不跟随重定向。

| State | 含义和操作 |
| --- | --- |
| NotAttempted（零值） | 尚未发送。检查 ErrConfig、ErrInput、ErrSize 或上下文 |
| Accepted / Warning | 已接收或仅有警告。后端可查询性需另行确认 |
| Partial / Rejected | 检查 RejectedSpans、ErrPartial 或 HTTPError。协议只给数量时无法定位单个 Span |
| Unknown | 超时、连接失败、重定向、服务端异常或响应损坏。先按 ID 核对，再决定是否重传 |

使用 `errors.Is` 检查上下文取消、超时和导出错误，使用 `errors.As` 读取 `otel.HTTPError`。关闭时停止调用 Export 即可。没有后台队列、全局 provider、自动插桩、Metrics 或 Logs。
