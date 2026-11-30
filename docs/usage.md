# 使用 Pigo

在目标项目目录运行 `pigo`。输入 `/login` 配置 API Key 或登录 ChatGPT，再用 `/model` 选择模型。 [安装指南](install.md) · [文档索引](README.md)

## 在终端里工作

| 想做什么 | 入口 |
| --- | --- |
| 查看交互命令和 CLI 参数 | 交互中输入 `/help`，或运行 `pigo --help` |
| 引用项目文件 | 用 `@` 选择文件，Pigo 在发送时读取文件快照 |
| 在任务运行中补充指令 | 按 Enter 发送 Steering |
| 排队等当前任务完成后再发送 | 按 Alt+Enter |
| 继续之前的任务 | 用 `/resume` 选择会话，或在原目录运行 `pigo --continue` |
| 浏览分支或手动压缩旧历史 | 使用 `/tree` 或 `/compact` |
| 配置本地模型或查看设置来源 | 运行 `pigo model add --help` 或 `pigo config show` |

Pigo CLI 默认直接执行模型请求的 Bash 命令。用 `pigo --allow-bash=false` 启动可恢复逐次确认，或在用户级 `settings.json` 中设置 `"permissions": {"bash": false}`。无审批界面时，这项设置会禁用模型的 Bash 工具。若只想审批特定命令，可以安装 [Bash 审批示例](extensions.md#bash-审批示例)。内置文件修改工具有各自的审批设置。Go SDK 仍通过 `AllowBash` 或用户设置启用 Bash。

已有会话按工作目录保存在 `~/.pigo/agent/sessions/`。要临时运行，可加 `--no-session`。

任务默认没有固定的模型轮数或总时长上限。可在 `settings.json` 的 `limits` 对象中设置 `turns` 或 `seconds`。工具调用次数和输出大小各有独立上限。

模型 HTTP 请求默认在连续 5 分钟没有收到响应数据时超时。限流、供应商过载和连接中断等暂时性错误，在本次请求尚未输出内容时默认最多重试 3 次，依次等待 2、4、8 秒，并遵守不超过 60 秒的 `Retry-After`。已完成的工具不会重跑。可在 `settings.json` 用 `httpIdleTimeoutMs` 设置空闲超时，`0` 表示关闭。`retry` 对象可设置 `enabled`、`maxRetries` 和 `baseDelayMs`，实际值可用 `pigo --show-config` 查看。

自动压缩在每次模型请求前检查上下文。任务内已有供应商用量时，Pigo 用该用量加上后续消息的估算值。接近上限时，Pigo 可以把当前任务较早的完整工具调用批次压成摘要，保留最近的调用及结果。历史仍可从会话记录查看。供应商明确报告上下文溢出且本次请求尚未输出内容时，Pigo 会尝试压缩并重试一次。可在 `/settings` 中调整自动压缩，或用 `/compact` 手动压缩。

## 从脚本和程序调用

用 `-p` 运行单次提示。加 `--mode json` 时，每行输出一个 JSON 事件。

```sh
pigo -p '解释当前项目的目录结构'
pigo --mode json --no-session -p '用一句话介绍 Pigo'
```

可通过 stdio RPC 管理运行与会话，或通过 Go SDK 在程序内使用 Pigo。 [RPC 客户端示例](../examples/rpc_client.py) · [架构与任务时序](architecture.md)
