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

## 真实模型冒烟

显式执行真实供应商冒烟前，需在进程环境中配置相应凭据。

```sh
PIGO_SMOKE_OPENAI=1 go test -v -count=1 ./internal/model/chatcompletions -run '^TestOpenAISmoke$'
PIGO_SMOKE_DEEPSEEK=1 go test -v -count=1 ./internal/model/chatcompletions -run '^TestDeepSeekSmoke$'
```
