# 系统提示与工具定义快照

[消息系统实现指南](../message-system.md)

## Pigo 如何实现

CLI 依据当前模型、工作区指令和可用工具组装本次任务的系统提示。上下文准备通过后，进入供应商调用前，`RecordPromptSnapshot` 将系统提示、工具名称、描述和参数 Schema 写成一条 `prompt_snapshot`。已知凭据会在入库前脱敏。如果完整内容与当前分支最近的快照相同，就沿用已有记录。

`LatestPromptSnapshot` 从当前分支末端向父节点回溯。切换分支后，可以查看该路径上的最近快照；分叉副本会携带其祖先路径上的快照。原生会话把提示保存在 `prompt`，导入 Pi 会话时还可用 `sections` 保留有序的提示段落。没有快照的旧会话仍可恢复。 [任务入口](../../internal/cli/cli.go) · [快照实现](../../internal/session/prompt_snapshot.go) · [分叉复制](../../internal/session/copy.go)

## 与 Pi 的差异

- **记录方式。** Pigo 每次保存完整快照，并在同一分支去重。Pi 把首份提示和工具表作为系统消息写入会话，后续通过 `sections`、`toolsAdded` 和 `toolsRemoved` 保存增量。Pigo 导入时沿分支把这些增量还原为完整快照。
- **恢复和压缩。** Pigo 快照供查阅。继续对话时，发送由当前配置组装的提示，工具注册和执行仍以当前权限为准。Pi 会重放系统消息变更来重建提示和工具声明，并可在压缩记录内保存完整的 `systemMessage`，作为压缩后上下文开头的系统消息。Pigo 把这类 Pi 检查点导入为历史快照。
- **查看入口。** `pigo session export ID` 输出完整 JSONL，可以按各记录的 `parent_id` 追踪快照归属。RPC `session/snapshot` 在会话空闲时返回当前分支最近的 `prompt_snapshot`。 [Pi 会话格式](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/docs/session-format.md) · [Pi 系统消息重放](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/ai/src/utils/transcript.ts)

## 源码和测试

从 `TestPromptCheckpointAndNativeToolPayload` 看工具返回图片、模型收到图片、切换权限后继续对话，以及切回旧分支查看原快照的完整链路。 [集成测试](../../internal/cli/message_payload_test.go)

## 相关模块

[会话树](session-tree.md) · [上下文编辑与 Pi 会话导入](context-edit.md)
