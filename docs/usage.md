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

输入 `@` 会先显示当前目录的候选，跨目录结果随后补齐。按 Enter 或 Tab 进入目录或插入文件。运行中可以继续选文件或用 Ctrl+V 粘贴截图。带文件引用或截图的消息会等当前任务结束后发送，文件内容在实际发送时读取。用 Ctrl+Q 或 `/queue` 查看队列，按 Enter 取回所选消息，按 Delete 移除。Alt+↑ 取回草稿能容纳的待发消息。

Pigo CLI 默认直接执行模型请求的 Bash 命令。用 `pigo --allow-bash=false` 启动可恢复逐次确认，或在用户级 `settings.json` 中设置 `"permissions": {"bash": false}`。无审批界面时，这项设置会禁用模型的 Bash 工具。若只想审批特定命令，可以安装 [Bash 审批示例](extensions.md#bash-审批示例)。内置文件修改工具有各自的审批设置。Go SDK 仍通过 `AllowBash` 或用户设置启用 Bash。

已有会话按工作目录保存在 `~/.pigo/agent/sessions/`。备份会话时保留 JSONL 文件即可，列表索引可从会话文件重建。要临时运行，可加 `--no-session`。 [会话索引](message-system/session-tree.md#会话列表与索引)

在 `/resume` 中输入会话名、关键词、路径或报错片段，可以搜索当前工作目录的已保存会话。正文搜索沿各会话的活动分支查找，包含已经压缩的原始消息和工具输出。用方向键选择命中，按 Enter 恢复会话并定位到该消息。之后发送新消息仍会从原来的会话末尾继续。

在 `/tree` 里选中旧用户消息，会回到该消息之前，并把原文放回输入框。编辑后发送即可在同一会话创建新分支。选中助手消息时，从该回复之后继续。选用 `Switch with summary` 可以把离开分支的摘要带到目标位置。会话树切换对话历史，磁盘上的工作区文件保留当前状态。

从 `/tree` 查到消息 ID 后，可用 `/context-edit ID TEXT` 替换当前分支发给模型的内容，或用 `/context-edit ID --omit` 隐藏该消息。原始消息保留在会话记录里。RPC 对应 `session/context_edit`，参数为 `id` 和 `text`，`text: null` 表示隐藏。`/import PATH` 导入 Pi v3 会话时会保留上下文编辑和压缩保留边界。

任务默认没有固定的模型轮数或总时长上限。可在 `settings.json` 的 `limits` 对象中设置 `turns` 或 `seconds`。工具调用次数和输出大小各有独立上限。

模型 HTTP 请求默认在连续 5 分钟没有收到响应数据时超时。限流、供应商过载和连接中断等暂时性错误，在本次请求尚未输出内容时默认最多重试 3 次，依次等待 2、4、8 秒，并遵守不超过 60 秒的 `Retry-After`。已完成的工具不会重跑。可在 `settings.json` 用 `httpIdleTimeoutMs` 设置空闲超时，`0` 表示关闭。`retry` 对象可设置 `enabled`、`maxRetries` 和 `baseDelayMs`，实际值可用 `pigo --show-config` 查看。

自动压缩在每次模型请求前检查上下文。任务内已有供应商用量时，Pigo 用该用量加上后续消息的估算值。接近上限时，从最新消息往回按 token 预算保留原文，默认目标为 20,000 token，可通过 `settings.json` 的 `compaction.keepRecentTokens` 调整。小窗口会自动降低保留目标，工具调用及其结果始终一起保留或压缩。

较早的历史会压成结构化摘要，记录目标、约束、进度、相关文件、验证结果和下一步。后续压缩会更新已有摘要，原始历史仍可从会话记录查看。摘要长度由模型输出上限和可用上下文决定。供应商明确报告上下文溢出且本次请求尚未输出内容时，Pigo 会尝试压缩并重试一次。可在 `/settings` 中调整自动压缩，或用 `/compact` 手动压缩。

系统提示和工具定义发生变更时，Pigo 会在当前分支保存快照。JSONL 导出的 `prompt_snapshot` 记录和 RPC 的 `session/snapshot` 可用于查看历史配置。恢复分支后，新请求使用当前系统提示和工具权限。

工具返回的图片与原工具调用一起保存，可在终端历史和 HTML 导出中查看。支持图片输入的模型可以读取这些图片。JSON 和 RPC 的 `tool_finished` 事件随工具结果发送图片和结构化详情。

### 可选的项目记忆

启用 Pigo Memory 后，可以请 Pigo 用 `pigo-memory__remember` 保存带来源的项目笔记，再用 `pigo-memory__recall` 在同一工作目录查回。持久会话满足触发条件后，会用当前模型在后台生成复盘草稿。请 Pigo 用 `pigo-memory__reviews` 查看草稿和来源消息 ID。要查原会话，仍可使用 `/resume`。 [Pigo Memory 安装和停用](extensions.md#pigo-memory-可选扩展)

### 可选的后台扩展任务

`/extension-tasks` 显示已启用扩展为当前会话提供的任务。用方向键浏览，按 Enter 查看所选任务的详情，按 Esc 关闭。未安装任务扩展时，面板没有任务，日常交互照常使用。

安装并启动 Subagents 的后台 worker 后，可要求 Pigo 在后台委派只读任务。默认情况下，任务完成时，主会话会在当前工具批次结束后收到通知，也可以在空闲时自动跟进。通知写入原会话，恢复会话时会去重。 [Subagents 配置](extensions.md#subagents-可选扩展)

## 从脚本和程序调用

用 `-p` 运行单次提示。加 `--mode json` 时，每行输出一个 JSON 事件。

```sh
pigo -p '解释当前项目的目录结构'
pigo --mode json --no-session -p '用一句话介绍 Pigo'
```

可通过 stdio RPC 管理运行与会话，或通过 Go SDK 在程序内使用 Pigo。 [RPC 客户端示例](../examples/rpc_client.py) · [架构与任务时序](architecture.md)

CLI 和 Go SDK 读取 `models.json` 中相同的兼容端点选项，包括 `maxTokensField` 和 `omitStreamUsage`。通过 CLI 添加自定义端点时，这两个选项分别对应 `--max-tokens-field` 和 `--omit-stream-usage`。

用 `pigo --read-only` 启动可限制模型工具权限。工具列表只提供读取权限的工具，分派时也执行同一限制。该选项可用于独立 RPC 子会话。

### Go SDK 的运行与消息队列

Go 宿主可以用 `Steer` 补充当前运行的指令，用 `FollowUp` 排队等当前运行成功后执行。用 `Snapshot` 读取运行状态，用 `WaitIdle` 等待自动跟进及清理完成。 [Go SDK 指南与代码示例](sdk.md)

### 运行事件

JSON、RPC 和 Go SDK 通过会话 ID、运行 ID、轮次 ID 和递增的 `seq` 关联同一任务。`turn_finished` 表示模型回复已完成。随后的 `turn_completed` 表示这一轮的工具结果已记录，并附带 `tool_results`。没有工具调用时，`turn_completed` 紧跟模型回复。中途失败或取消的轮次可能缺少 `turn_completed`，运行结果以 `run_finished` 为准。

`tool_progress` 是扩展工具执行中的可选进度事件，使用 `tool_call_id` 关联最终工具结果。交互会话在运行中收到扩展完成消息时发布 `extension_received` 事件，用 `extension_message_id` 关联扩展和任务。会话 JSONL 使用 `extension_message` 记录保存消息。 [扩展协议](extensions/protocol-v1.md#工具进度)

`compaction_started` 在发出摘要请求前发布，`compaction_finished` 报告摘要保存成功或失败、取消等结果。`compaction.reason` 为 `manual`、`threshold` 或 `overflow`。单独运行 `--compact` 时，压缩事件使用自己的运行 ID。`retry_scheduled` 带原因、重试次数、上限及等待毫秒数，覆盖暂时性故障和压缩后的溢出恢复。

RPC 的 `session/idle` 在当前操作结束且没有自动接续的跟进任务时发送。`pending_count` 提供仍在等待用户处理的队列条数，例如取消后留下的消息。

握手响应声明 `session/snapshot/run_text` 能力时，客户端可请求 `include_run_text: true` 恢复当前运行的分轮回复。快照字段和事件接续方式见协议说明。 [RPC 断线重连](message-system/events.md#rpc-断线重连)
