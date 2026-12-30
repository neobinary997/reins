# 在 Langfuse 查看运行和回归

按[安装说明](../releases/v0.2.0.md#安装发布版本)安装集成模块后，导入 `github.com/neobinary997/reins/integrations/langfuse`。实测 Go 1.26.0、1.27.5 和自托管 Langfuse OSS 4.107.0，OpenAPI 4。Cloud 和旧版认证未验证。**同一个 Run 在同一个项目中只上传一次 Trace**。首次上传时选择独立 Trace 或实验，后续通过 `ExportReport` 补分。重复上传 Trace 在该版本会产生重复观测。

## 本机复现

需要 Docker Compose、curl、shasum、openssl 和 Bash。在仓库根目录运行。脚本校验固定版本的[官方 Compose 文件](https://github.com/langfuse/langfuse/blob/v4.107.0/docker-compose.yml)，生成独立项目、卷和随机凭证，关闭遥测，只将网页和 API 绑定到 127.0.0.1。配套镜像沿用官方配置，部分依赖使用浮动标签。不要使用生产账号或已有项目。

```sh
lf=$(mktemp -d)
bash integrations/testdata/langfuse.sh "$lf" 13307
. "$lf/client.env"
out=$(mktemp -d)
go run ./examples/coding -out "$out"
(
  cd integrations
  go mod download
  go run ./examples/csv "$out"/experiments/*.json
  go run ./examples/csv -mode experiment "$out"/experiments/*.json
  go run ./examples/csv -mode scores "$out"/experiments/compatible-*.json
  REINS_LANGFUSE_LIVE=1 REINS_CSV_DIR="$out" go test -count=1 -v -run TestLiveCSVReadback ./langfuse
)
```

用 `$lf/.env` 中的 LANGFUSE_INIT_USER_EMAIL 和 LANGFUSE_INIT_USER_PASSWORD 登录 [本机项目](http://127.0.0.1:13307/project/reins-demo/experiments)。不要将环境文件、密钥或完整服务日志放入仓库。选中 compatible 和 regression，点击 Compare，将 compatible 设为 Baseline。两条记录各有 18 个观测、5 条评分。TestCSV 都通过，TestCompatibility 从通过变为失败，任务分从 1 降至 0。再次演示时使用新生成的归档。

[回归对比截图](evidence/csv.png) · [调用树截图](evidence/tree.png) · [多轮配对截图](evidence/multi.png) · [实测结果](../otel-langfuse-plan.md#发布前评审复验)

只验多轮入口时，在子模块运行 `REINS_LANGFUSE_LIVE=1 go test -count=1 -v -run TestLiveExperiments ./langfuse`。它用真实 batch.Run 与预设库存模型创建四个实验、八条独立 Trace，并用 experiment-items 查询每个用例。要单独验收 Trace 和补分，请另生成全新 CSV 归档，将 REINS_CSV_RUN 设为 compatible 对应的 Run JSON，再运行 `REINS_LANGFUSE_LIVE=1 go test -count=1 -v -run 'TestLiveTrace|TestLiveScores' ./langfuse`。TestLiveScores 在内存中将 v1 的 instruction 诊断分从 insufficient_evidence 改成 pass，等相同 ID 的新值可见且仍为 5 条，再用原报告提交 v2，核对两个版本共 10 条及任务分不变。查询最多等待 90 秒，超时报告最后的可见数量。启动脚本将 Compose 就绪等待限制在 180 秒，之后最多进行 60 次健康检查。

## 应用调用

`NewFromEnv` 只在显式调用时读取 LANGFUSE_BASE_URL、LANGFUSE_PROJECT_ID、LANGFUSE_SECRET_KEY。三项必填，无云端回退。也可用 `New(Config{BaseURL: base, ProjectID: project, SecretKey: key, Aliases: aliases})`。代理路径前缀会保留。远端要求 HTTPS。使用 Bearer 密钥、langfuse-project-id 和 x-langfuse-ingestion-version 4。遵循[通用导出的脱敏与失败处理规则](opentelemetry.md#处理回执)，检查名和 Variant 默认也用摘要，Aliases 可指定安全名称。

以下片段使用已验证的 Run 和已有报告，独立的 ctx 由应用设置期限。保留原执行结果和评测结果，对导出错误单独处理。

```go
client, err := langfuse.NewFromEnv()
if err != nil {
    return err
}
receipt, err := client.ExportTrace(ctx, run)
if err != nil {
    return err
}
fmt.Println(receipt.TraceID, receipt.State)
scores, err := client.ExportReport(ctx, report, langfuse.ReportOptions{
    Version: "csv-v1",
    Run:     &run,
})
for _, s := range scores {
    fmt.Println(s.ID, s.State)
}
return err
```

- **独立调用树**　[OTLP 接入](https://langfuse.com/integrations/native/opentelemetry) 路径为 `/api/public/otel/v1/traces`。依次映射 agent、span、generation、span、tool。排队成功后使用 Observations v2 按 Trace ID 查询。毫秒内结束的并列记录在 UI 可能换序，以 reins.number 和原始时间为准。
- **补分**　只调用 ExportReport。只有磁盘报告时用 `Timestamp: originalEnd` 替代 Run，保存并复用同一结束时间。若还提供 Run，核对 Trace v1 版本、显式父子归属、Run ID、工作量及 Token 汇总，归档时单调时钟丢失，耗时不参与相等判断。报告本身只生成分类分，配置 `Case: &spec` 后按 Experiment.Outcomes 增加已知布尔分。缺失检查不清空旧成绩。不同版本的 ID 不同，名称相同，按回执 ID 区分版本。
- **接口约束**　[评分接口](https://langfuse.com/docs/evaluation/evaluation-methods/scores-via-sdk) 使用 POST /api/public/scores。每次发送只含一项的数组。202 代表入队，207 只给总数，单项请求保留精确失败范围。重复上传用相同版本、Run、层级、检查名和毫秒级时间戳更新。规则变化时更换版本。诊断、检查异常和必选失败分别保留，理由和原始错误不外发。用 v3/scores 按 ID 或 traceId 核验，布尔值回读为 true 或 false。
- **实验**　直接调用 `out, err := client.ExportBatch(ctx, result)`。使用冻结计划校验整批。不同检查映射到同一外发名称时，整批在发送前返回 `otel.ErrInput`。同一检查可跨样本和轮次复用。按轮和用例关联，先上传带[实验属性](https://langfuse.com/integrations/native/opentelemetry/experiments)的调用树，再以 SuiteRevision 为评测版本上传成绩。每轮实验名含 Variant 安全名、批次摘要及轮次。只传稳定用例标识和标明 redacted 的停止原因及任务结论。不会创建或同步远端数据集。Archive.Restore 默认没有 Input，应用可按 CaseID、RunID 重新挂回保存的完整 Trace。
- **覆盖率**　Planned 为计划位置，Sent 为已接收的 Trace，Missing 为无 Trace 位置，Failed 包含已发 Trace 后评分失败的样本。逐样本检查 Trace、Scores、MissingReport 和 Err，局部失败不会回滚已有数据。Samples 含本地原始 ID，避免整项写日志。多轮覆盖、未知和回归仍用 [batch.Compare](../batch.md#跨轮统计比较)。

## 排查与清理

401 检查项目和密钥，429 先核对限流。接收回执不保证可见，先查 API 再决定是否补分。遇到启动超时，在专用目录执行 `docker compose ps`，核对镜像和端口。官方 [Docker 部署](https://langfuse.com/self-hosting/deployment/docker-compose) 与[初始化](https://langfuse.com/self-hosting/administration/headless-initialization)说明可供对照。停止调用导出器即可关闭。以下命令只清理本次创建的专用目录中的项目和凭证。

```sh
(
  cd "${lf:?}" || exit 1
  env -i PATH="$PATH" HOME="$HOME" docker compose -f compose.yaml down -v &&
    rm -f .env client.env
)
unset LANGFUSE_BASE_URL LANGFUSE_PROJECT_ID LANGFUSE_SECRET_KEY
go run ./examples/coding -compare "$out"/experiments/compatible-*.json "$out"/experiments/regression-*.json
bash scripts/check-offline.sh
```
