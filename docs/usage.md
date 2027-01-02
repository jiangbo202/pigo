# 使用 Pigo

在目标项目目录运行 `pigo --permissions review`，可在文件写入和 Shell 执行前逐次确认。输入 `/login` 配置 API Key 或登录 ChatGPT，再用 `/model` 选择模型。 [安装指南](install.md) · [文档索引](README.md)

## 在终端里工作

| 想做什么 | 入口 |
| --- | --- |
| 查看交互命令和 CLI 参数 | 交互中输入 `/help`，或运行 `pigo --help` |
| 引用项目文件 | 用 `@` 选择文件，Pigo 在发送时读取文件快照 |
| 用外部编辑器修改草稿 | 按 Ctrl+G，或输入 `/editor` |
| 在任务运行中补充指令 | 按 Enter 发送 Steering |
| 排队等当前任务完成后再发送 | 按 Alt+Enter |
| 继续之前的任务 | 用 `/resume` 选择会话，或在原目录运行 `pigo --continue` |
| 浏览分支或手动压缩旧历史 | 使用 `/tree` 或 `/compact` |
| 查看用量、导入或导出会话 | 使用 `/session`、`/import` 或 `/export`。 [会话导入、导出和用量](#会话导入导出和用量) |
| 查看文件修改或撤销某一项 | 使用 `/changes` 或 `/undo CHANGE_ID --apply` |
| 配置本地模型或查看设置来源 | 运行 `pigo model add --help` 或 `pigo config show` |
| 排查配置、会话和扩展问题 | 运行 `pigo doctor` |

输入 `@` 会先显示当前目录的候选，后台边扫描边补充跨目录结果。支持按文件名模糊搜索，例如用 `cfg` 找到 `config.go`，更贴近输入的文件名优先。用方向键选中的候选会在扫描结果更新时保留。按 Enter 或 Tab 进入目录或插入文件。运行中可以继续选文件或用 Ctrl+V 粘贴截图。带文件引用或截图的消息会等当前任务结束后发送，文件内容在实际发送时读取。用 Ctrl+Q 或 `/queue` 查看队列，按 Enter 取回所选消息，按 Delete 移除。Alt+↑ 取回草稿能容纳的待发消息。

文件名本身以 `@` 开头时，引用包含两个 `@`，例如 `@@types/global.d.ts`。中文标点和全角空格之后也可以输入 `@` 打开补全，选中的路径会保留文件名原有的空格。

空闲时按 Ctrl+G 可用 `VISUAL` 指定的编辑器修改当前草稿，未设置时使用 `EDITOR`。编辑器退出后将内容填回输入框，由你决定何时发送。全屏模式在编辑期间会把会话历史留在终端回滚区。全屏调整窗口大小时会保留阅读位置。可用 Page Up、Page Down 或鼠标滚轮翻阅，按 **Control + Fn（🌐）+ →**（macOS）或 **Ctrl+End** 回到最新消息。

支持 OSC 8 超链接的终端可以打开 Markdown 回复中的本地文件链接。相对路径从工作目录解析，`:12` 或 `#L12` 等行号后缀仍可写在链接里。含空格的路径可用 `[说明](<文档/使用 指南.md:12>)`。

内置 `read` 和 `edit` 优先查找原样输入的工作区相对路径，文件不存在时再尝试 macOS 常见文件名拼写和 Unicode 空格变体。`write` 按原样使用文件名。

`read` 也可以读取工作区里的 PNG、JPEG、WebP、GIF 和 BMP，工具结果会带上实际命中的文件名和图片。行号范围用于读取文本。

在 `/model` 中可用 `opus55`、`55opus` 等简写搜索模型，也可以加供应商缩小范围。按 Enter 切换当前会话的模型，按 Ctrl+S 同时保存为新会话的默认模型。

Pigo CLI 默认直接执行模型请求的 Bash 命令。用 `pigo --allow-bash=false` 启动可恢复逐次确认，或在用户级 `settings.json` 中设置 `"permissions": {"bash": false}`。无审批界面时，这项设置会禁用模型的 Bash 工具。若只想审批特定命令，可以安装 [Bash 审批示例](extensions.md#bash-审批示例)。内置文件修改工具有各自的审批设置。Go SDK 仍通过 `AllowBash` 或用户设置启用 Bash。

已有会话按工作目录保存在 `~/.pigo/agent/sessions/`。JSONL 保存会话，旁边的 `.jsonl.changes` 目录保存撤销所需的文件记录。需要保留撤销能力时一起备份，列表索引可以重建。要临时运行，可加 `--no-session`。 [会话索引](message-system/session-tree.md#会话列表与索引)

在 `/resume` 中输入会话名、关键词、路径或报错片段，可以搜索当前工作目录的已保存会话。正文搜索沿各会话的活动分支查找，包含已经压缩的原始消息和工具输出。用方向键选择命中，按 Enter 恢复会话并定位到该消息。之后发送新消息仍会从原来的会话末尾继续。

在 `/tree` 里选中旧用户消息，会回到该消息之前，并把原文放回输入框。编辑后发送即可在同一会话创建新分支。选中助手消息时，从该回复之后继续。选用 `Switch with summary` 可以把离开分支的摘要带到目标位置。会话树切换对话历史，磁盘上的工作区文件保留当前状态。

从 `/tree` 查到消息 ID 后，可用 `/context-edit ID TEXT` 替换当前分支发给模型的内容，或用 `/context-edit ID --omit` 隐藏该消息。原始消息保留在会话记录里。RPC 对应 `session/context_edit`，参数为 `id` 和 `text`，`text: null` 表示隐藏。

任务默认没有固定的模型轮数或总时长上限。可在 `settings.json` 的 `limits` 对象中设置 `turns` 或 `seconds`。工具调用次数和输出大小各有独立上限。

模型 HTTP 请求默认在连续 5 分钟没有收到响应数据时超时。限流、供应商过载和连接中断等暂时性错误，在本次请求尚未输出内容时默认最多重试 3 次，依次等待 2、4、8 秒，并遵守不超过 60 秒的 `Retry-After`。已完成的工具不会重跑。可在 `settings.json` 用 `httpIdleTimeoutMs` 设置空闲超时，`0` 表示关闭。`retry` 对象可设置 `enabled`、`maxRetries` 和 `baseDelayMs`，实际值可用 `pigo --show-config` 查看。

自动压缩在每次模型请求前检查上下文。任务内已有供应商用量时，Pigo 用该用量加上后续消息的估算值。接近上限时，从最新消息往回按 token 预算保留原文，默认目标为 20,000 token，可通过 `settings.json` 的 `compaction.keepRecentTokens` 调整。小窗口会自动降低保留目标，工具调用及其结果始终一起保留或压缩。

较早的历史会压成结构化摘要，记录目标、约束、进度、相关文件、验证结果和下一步。手动或自动压缩成功后，会话会在对应位置提示模型将使用摘要，原始消息仍可翻阅。恢复会话时也能看到该提示。后续压缩会更新已有摘要。摘要长度由模型输出上限和可用上下文决定。供应商明确报告上下文溢出且本次请求尚未输出内容时，Pigo 会尝试压缩并重试一次。可在 `/settings` 中调整自动压缩，或用 `/compact` 手动压缩。

系统提示和工具定义发生变更时，Pigo 会在当前分支保存快照。JSONL 导出的 `prompt_snapshot` 记录和 RPC 的 `session/snapshot` 可用于查看历史配置。恢复分支后，新请求使用当前系统提示和工具权限。

工具返回的图片与原工具调用一起保存，可在终端历史和 HTML 导出中查看。支持图片输入的模型可以读取这些图片。JSON 和 RPC 的 `tool_finished` 事件随工具结果发送图片和结构化详情。

### 会话导入、导出和用量

用 `/import PATH` 导入 Pigo 或 Pi v3 JSONL，导入结果保存为新会话。路径含空格时可以用引号，例如 `/import "Pi 会话.jsonl"`。Pi 导入保留支持的上下文编辑、压缩边界和原文件中已记录的用量。此前通过旧版 Pigo 导入、缺少用量的会话，可以用原始 Pi JSONL 重新导入补齐。

`/export` 默认在当前工作目录生成 `pigo-会话ID.html`。也可用 `/export 会话.html` 指定文件名，或用 `/export 会话.jsonl` 导出持久会话的完整记录。交互导出使用新文件。HTML 正文显示所选分支，JSONL 保留完整会话树。

`/session` 和 HTML 页首都汇总会话各分支已记录的用量，包括模型回复、压缩、分支摘要，以及 Pi 导入的工具结果、缓存预热和扩展 `usage` 记录（如 `subagent`）。输入 token 包含缓存读写，读写数量另列。只有部分请求记录了费用时，估算金额标为 `partial`。

在终端里也可以导入会话，或将已保存会话的 HTML 输出重定向到文件。

```sh
pigo session import "Pi 会话.jsonl"
pigo session list
pigo session export-html SESSION_ID > 会话.html
```

### 权限档位

| 档位 | 行为 |
| --- | --- |
| `--permissions review` | 内置写入和 Shell 默认需要交互确认。运行脚本时可用 `--allow-write` 或 `--allow-bash` 单独授权。 |
| `--permissions read-only` | 模型只能使用只读本地工具。当前会话也禁用 `!` 和 `!!` 直连 Shell、撤销以及可执行扩展。 |
| `--permissions isolated` | Linux 上用 Bubblewrap 运行 Shell。工作目录挂载到 `/workspace`，命令使用独立的网络命名空间和临时 HOME。可执行扩展停用。命名空间不可用时命令失败。 |

隔离档位要求 Linux 的 `/usr/bin/bwrap` 或 `/bin/bwrap`，并要求 Pigo 配置与会话目录位于工作目录外。Shell 看到工作目录和只读的系统运行时目录，`/proc` 为空。Pigo 本身仍使用配置中的模型连接。 [Bubblewrap 文档](https://github.com/containers/bubblewrap)

### 审查和撤销改动

持久会话中，内置 `edit` 和 `write` 在写入前会单独保存文件的原始内容和预期结果。用 `/changes` 列出记录，`/changes CHANGE_ID` 查看 diff。状态 `applied` 表示成功的工具结果已经保存，`unknown` 表示任务结束时未能确认操作结果，`undone` 表示已记录撤销。Shell 和扩展写入的文件不在这份记录内。文件快照只保存在本地私有会话目录，单会话最多 64 MiB。达到上限时，开启新会话可继续使用这些工具。

在当时执行文件工具的工作目录确认后，运行 `/undo CHANGE_ID --apply`。每次处理一个文件，先检查当前内容和权限是否匹配该记录的写入结果。发现后续改动时会保留文件并报告冲突。同一文件改过多次时，从最新记录开始撤销。也可以在离开终端会话后使用以下命令。

```sh
pigo session changes SESSION_ID
pigo session changes SESSION_ID CHANGE_ID
pigo session undo SESSION_ID CHANGE_ID --apply
```

### 本地诊断

交互任务结束时显示状态、轮数、工具状态、耗时、已报告的 token 数和可用的估算费用。`pigo doctor` 可在未登录时运行，检查本地配置、模型凭据是否已配置、会话目录和已启用的扩展包。`pigo doctor --json` 输出去除本地路径和凭据值的报告。要检查扩展是否能启动，可加 `--probe-extensions`，它会与已授权的可执行扩展握手。诊断命令不发模型请求，也不会执行密码管理器命令。

### 可选的项目记忆

启用 Pigo Memory 后，可以请 Pigo 用 `pigo-memory__remember` 保存带来源的项目笔记，再用 `pigo-memory__recall` 在同一工作目录查回。持久会话满足触发条件后，会用当前模型在后台生成复盘草稿。请 Pigo 用 `pigo-memory__reviews` 查看草稿和来源消息 ID。要查原会话，仍可使用 `/resume`。 [Pigo Memory 安装和停用](extensions.md#pigo-memory-可选扩展)

### 可选的后台扩展任务

`/extension-tasks` 显示已启用扩展为当前会话提供的任务。用方向键浏览，按 Enter 查看所选任务的详情，按 Esc 关闭。未安装任务扩展时，面板没有任务，日常交互照常使用。

可以直接要求 Pigo 在后台委派只读任务。Subagents 1.2.0 搭配支持自动启动的宿主时无需手动运行 worker。默认情况下，任务完成时，主会话会在当前工具批次结束后收到通知，也可以在空闲时自动跟进。通知写入原会话，恢复会话时会去重。 [Subagents 配置](extensions.md#subagents-可选扩展)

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
