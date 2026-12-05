# Go SDK

在 Go 程序里导入 `github.com/jiangbo202/pigo/sdk`，用 `sdk.Open` 创建会话。SDK 与 CLI 共用模型、工具和会话逻辑。宿主可以沿用本地模型配置，也可以通过 `sdk.Options` 注入供应商、工具、命令和审批回调。

## 快速开始

从 Pigo 源码目录运行下面的离线示例。示例注册本地模拟模型和只读工具，展示如何调用 `Prompt` 并接收工具事件。

```sh
go run ./examples/sdk
```

[离线示例源码](../examples/sdk/main.go) · [SDK API 源码](../sdk/sdk.go)

## 在运行中发送消息

| 方法 | 送达时机 | 如何确认 |
| --- | --- | --- |
| `Steer(text)` | 当前运行的下一轮。内容作为纯文本补充指令。 | `sdk.Steered` 事件带有指令内容和当前 Run ID。 |
| `FollowUp(text)` | 当前运行成功后。同一会话开启新的运行。 | 下一次 `sdk.RunStarted` 带有新的 Run ID。用该 ID 关联回复和运行结果。 |

两个方法均可从其他 goroutine 或同步的 `Observe` 回调调用。返回 `nil` 表示入队成功。队列最多容纳 16 条待发消息，每条最多 1 MiB，且内容须包含非空白字符。空闲、手动压缩或会话关闭时会拒绝入队。当前运行结束时，仍未送达的补充指令会丢弃。宿主也可以在成功的 `sdk.RunFinished` 回调中排入跟进，但这个时点已无法给结束的运行追加补充指令。

在用户的 `settings.json` 中可用 `steeringMode` 和 `followUpMode` 配置投递方式。两者都接受 `all` 和 `one-at-a-time`。默认每轮投递全部补充指令，跟进消息则按入队顺序逐条执行。将 `followUpMode` 设为 `all` 时，Pigo 以空行连接当时队列中的跟进消息，再用一轮新的运行处理这条提示。

### 在回调中补充指令并排入跟进

把已配置模型的 `sdk.Options` 传给下例。它在首轮完成时追加一条补充指令和一条跟进，并用 Run ID 区分跟进中的模型回复。

```go
package example

import (
	"context"
	"errors"
	"fmt"

	"github.com/jiangbo202/pigo/sdk"
)

func Run(ctx context.Context, opts sdk.Options) error {
	var session *sdk.Session
	var firstRun string
	var submitted bool
	var queueErr error
	opts.Observe = func(event sdk.Event) {
		switch event.Type {
		case sdk.RunStarted:
			if firstRun == "" {
				firstRun = event.RunID
			}
		case sdk.TurnCompleted:
			if !submitted {
				submitted = true
				queueErr = errors.Join(
					session.Steer("补充说明每一步的原因"),
					session.FollowUp("给出三条验证建议"),
				)
			}
		case sdk.Steered:
			fmt.Println("补充指令已送达", event.RunID)
		case sdk.TurnFinished:
			if event.RunID != firstRun && event.Message != nil {
				for _, block := range event.Message.Blocks {
					if block.Value != "" {
						fmt.Println("跟进回复", block.Value)
					}
				}
			}
		}
	}

	var err error
	session, err = sdk.Open(opts)
	if err != nil {
		return err
	}
	defer session.Close()

	reply, err := session.Prompt(ctx, "给出升级 Go 依赖的步骤")
	fmt.Print(reply)
	return errors.Join(queueErr, err)
}
```

## 观察状态、等待和取消

- `Snapshot()` 可在运行中或同步回调内读取。它返回会话 ID、当前模型、最近的 Run ID 以及 `Busy` 和 `Closed`。首次运行事件前 Run ID 为空，切换会话会清除上次 Run ID，关闭会话会清除两个 ID。自动跟进期间 `Busy` 持续为 `true`。
- `Prompt(ctx, text)` 在整批运行完成后返回最初运行的回复。最初运行中若收到补充指令，返回的是该运行的最终回复。后续运行的模型回复通过 `Observe` 的 `sdk.TurnFinished` 获取，运行结果以 `sdk.RunFinished` 为准。若跟进失败，`Prompt` 会同时返回最初的回复和错误。
- `WaitIdle(ctx)` 等待当前提示或手动压缩、自动跟进及清理完成。传给它的上下文结束只会中断等待。请在同步的 `Observe` 和 `Approve` 回调之外调用。
- `Cancel()` 或结束传给 `Prompt` 的上下文会取消整批任务。宿主随后可用独立的上下文调用 `WaitIdle` 等待清理。`Close()` 也会取消运行，可从同步观察回调内调用。取消、关闭或运行失败时，SDK 中尚未发送的消息会丢弃。

用 `errors.Is(err, context.Canceled)` 判断调用方取消。模型运行错误可用 `errors.As` 读取 `*sdk.RunError`，其中包含退出码 `Code`、错误类别 `Category` 和脱敏消息 `Message`。

[运行事件](usage.md#运行事件) · [事件实现与 RPC 生命周期](message-system/events.md) · [SDK 回归测试](testing.md#兼容性回归)
