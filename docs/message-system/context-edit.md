# 上下文编辑与 Pi 会话导入

[消息系统实现指南](../message-system.md)

## Pigo 如何实现

1. 用户通过 `/tree` 找到消息 ID，然后追加一条 `context_edit`。目标必须是当前分支上的用户消息、运行中补充的消息、助手消息或工具结果。内容已经被压缩时，需回到较早的检查点再编辑。
2. 组装上下文时，从当前分支选择最新的压缩摘要及其保留范围，然后收集该范围内的编辑。同一个目标有多次编辑时，最后一次生效。替换内容沿用原角色；工具结果的调用 ID、状态和详情继续保留。
3. 投影会按调用 ID 检查助手的工具调用及其结果。隐藏结果时移除对应调用，隐藏助手调用时也移除对应结果。保留工具调用时沿用原参数，避免把旧结果归到不同的输入。助手内容或调用集合发生变化时，清除该消息的供应商重放数据。
4. 在 `/tree` 切回编辑节点之前，同一条原始消息会恢复原来的上下文内容。完整 JSONL 导出保留各分支的原记录及其编辑。

入口是 `Journal.EditContext`，核心逻辑是 `contextRecords`、`replaceContent` 和 `reconcileToolMessages`。RPC 接口为 `session/context_edit`，参数为 `{"id":"消息ID","text":"替换文本"}`，把 `text` 设成 `null` 即可隐藏。当前终端和 RPC 入口接收文本替换，内部和 Pi 导入还可处理受校验的内容块。 [上下文编辑实现](../../internal/session/context_edit.go) · [RPC 分派](../../internal/cli/rpc.go) · [终端用法](../usage.md)

例如，某条工具结果包含过长的日志。用 `/context-edit ID 测试通过，共 18 项` 可以让下一次模型请求只看到这一句，原调用和状态仍在。若改用 `/context-edit ID --omit`，模型上下文会同时移除该结果及其对应调用。切回编辑之前的分支位置，就能再次使用原日志。

## 与 Pi 的差异

| 行为 | Pigo | Pi |
| --- | --- | --- |
| 编辑记录 | 写入 `target_id` 和可选的 `message`。导入的自定义消息按用户内容保存。 | 写入 `targetId` 和 `replacement`，自定义消息可保留独立角色。 |
| 工具调用配对 | 在会话投影时移除失配的调用或结果。替换中的工具调用必须沿用原消息的调用 ID 和工具名。 | 会话投影应用内容替换。通用模型转换层遇到缺少结果的调用时，可补入一条 `No result provided` 错误结果。 |
| 压缩边界 | 原生记录使用 `Through` 表示最后一条被摘要的记录。导入 Pi 时映射 `firstKeptEntryId`，用 `first_kept` 表示第一条保留记录。摘要投影为带历史说明的用户消息。 | 原生压缩记录使用 `firstKeptEntryId`，在 Agent 上下文中保留 `compactionSummary` 等专门的消息类型。 |

读实现可以从 `Store.Import` 进入。它先校验和转换，再写入新的会话文件。导入包含分支、压缩边界和历史工具结果。无法解析的压缩保留边界会导致导入报错，历史工具调用只参与上下文重建。 [Pigo 导入](../../internal/session/import.go) · [Pi 会话投影](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/session-manager.ts) · [Pi 工具结果配对](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/ai/src/api/transform-messages.ts)

导入时保存模型回复、压缩、分支摘要、工具结果和独立 `usage` 条目中的已记录用量及费用。Pi 的 `input` 只含未缓存的 token，转成 Pigo 记录时输入总量加入缓存读写，读写分项继续保留。独立用量条目参与 `/session` 和 HTML 的会话汇总，每条计入一次。 [用量汇总](../../internal/session/usage.go) · [会话导入、导出和用量](../usage.md#会话导入导出和用量)

## 源码和测试

从 RPC 上下文编辑测试看一次修改如何进入下一次模型请求，再从 Pi 导入测试看分支、压缩边界及旧版工具图片如何恢复。 [RPC 测试](../../internal/cli/rpc_test.go) · [导入测试](../../internal/session/import_test.go)

## 相关模块

[会话树](session-tree.md) · [系统提示与工具定义快照](prompt-snapshots.md)
