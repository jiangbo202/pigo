# 回归测试与模型冒烟

[开发与贡献](development.md)

## 运行修复任务

`testdata/repair` 包含一个故意失败的测试。先构建二进制，再将夹具复制到临时目录，用已配置的模型演练读取、修复和测试。

```sh
go build -o ./pigo ./cmd/pigo
pigo_bin="$PWD/pigo"
fixture="$(mktemp -d)"
cp -R testdata/repair/. "$fixture"
(
  cd "$fixture"
  "$pigo_bin" --model deepseek/deepseek-flash --allow-write --allow-bash \
    -p '先运行 go test ./...，读取实现与测试，只修复 Total，再重新测试并总结。'
)
```

离线回归可单独运行 `go test ./internal/agent -run '^TestRepairFixture$'`。

## 兼容性回归

在 Go 模块目录运行。SDK 请求格式测试使用本机回环 HTTP 夹具，RPC 测试使用模拟模型。

```sh
go test ./sdk -run 'TestConfiguredEndpointRequestOptions|TestRunErrorKeepsCategoryAndRedactsCredentials'
go test -race ./sdk -run 'TestSessionSnapshotAndWaitIdle|TestSnapshotUsesResumedModel|TestObserverCanCloseSession|TestSDKPromptQueue'
go test ./internal/cli -run 'TestRPCSnapshotRecoversRunTextBeyondEventWindow|TestScreenCompletesWorkspaceDirectoriesAndFiles|TestFileCompletionIgnoresCanceledScan'
go test ./internal/session -run 'TestSessionIndexRebuildsAndTracksRename|TestSessionIndexReadsFormattedRecordsAndIgnoresUncommittedTail'
go test ./internal/extensions
```

SDK 回归检查默认与旧版兼容端点的请求字段、错误类别和凭据脱敏，也验证补充指令的送达、逐条及合并跟进、取消或失败后的队列清理。RPC 回归发送 100 个文本片段，检查超过最近事件窗口后仍可恢复分轮文本。会话索引回归覆盖改名、损坏重建和未提交尾记录。

## 性能基准

```sh
go test ./internal/cli -run '^$' -bench 'Benchmark(TerminalHistory|WorkspaceFileMatches)$' -benchmem -count=3
go test ./internal/session -run '^$' -bench '^BenchmarkOpenLongJournal$' -benchmem -count=3
go test ./internal/extensions -run '^$' -bench '^BenchmarkExtensionHandshake$' -count=3
```

终端和会话基准使用 Go 测试夹具。单次扩展握手基准测量本地探测成本，其中四次探测子基准按顺序执行。验证真实启动路径时，可用临时 `PIGO_AGENT_DIR` 配置模型并安装多个扩展，运行 `pigo --log-level debug` 查看各扩展的 `handshake_ms`。会话列表应分别记录首次构建索引和索引命中时的耗时。

## 真实模型冒烟

显式执行真实供应商冒烟前，需在进程环境中配置相应凭据。

```sh
PIGO_SMOKE_OPENAI=1 go test -v -count=1 ./internal/model/chatcompletions -run '^TestOpenAISmoke$'
PIGO_SMOKE_DEEPSEEK=1 go test -v -count=1 ./internal/model/chatcompletions -run '^TestDeepSeekSmoke$'
```
