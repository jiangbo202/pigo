# 会话树

[消息系统实现指南](../message-system.md)

## Pigo 如何实现

每条会话记录有 `id` 和 `parent_id`。当前节点称为 `head`，会话层沿父节点回溯得到当前分支；`/tree` 列出可导航的历史节点，并可用 `all`、`no-tools`、`user` 或 `labeled` 筛选。普通切换节点会追加一条 `select` 记录，重新打开 Pigo 会话时可以恢复该位置。树切换只涉及对话历史，工作区文件继续保有磁盘上的内容。 [日志与分支指针](../../internal/session/journal.go) · [树投影](../../internal/session/tree.go)

| 操作 | Pigo 的结果 |
| --- | --- |
| `/tree` 选择较早的用户消息 | 回到该消息的父节点，把原文字和已保存的图片附件恢复到草稿。修改并发送后，同一会话文件新增一条分支。 |
| `/tree` 选择助手回复 | 从这条回复之后继续。若选中点带有尚未完成的工具调用，恢复逻辑会写入中断结果，已有执行记录继续沿用。 |
| `Switch with summary` | 使用当前模型汇总从目标位置或共同祖先之后离开的记录。摘要请求不提供工具，成功后用同一条 `branch_summary` 记录保存摘要、用量和新位置。 |

可信项目中，已授权扩展提供的项目参考资料脱敏后随请求作为背景发送。摘要范围仍限于离开的分支记录。 [项目参考上下文](../extensions/protocol-v1.md#项目参考上下文)
| `/fork` 或 `/clone` | `/fork` 以选中用户消息之前的祖先路径创建独立会话，并恢复其文字和图片草稿。`/clone` 复制当前分支，两者都保留祖先记录 ID 及有效标签。 |

RPC 提供 `session/tree`、`session/branch`、`session/fork` 和 `session/label`。带摘要的分支切换先返回接受状态，最后通过 `session/operation` 返回结果。返回的 `draft_image_count` 表示恢复的图片数量，下一条 RPC `prompt` 可设置 `use_draft_images: true` 发送这些图片。想同时理解上下文编辑、压缩和提示快照，可以先在树中切换一次，再观察当前路径上有哪些对应记录。 [终端入口](../../internal/cli/session_nav.go) · [分支摘要](../../internal/cli/branch_summary.go) · [祖先复制](../../internal/session/copy.go) · [RPC 分派](../../internal/cli/rpc.go)

## 会话列表与索引

Pigo 以工作目录对新会话分组，并兼容旧版平铺的会话文件。RPC 的 `session/list` 和 `pigo --continue` 按当前工作目录查找。每个会话目录可生成 `.index-v1.json`，内部保存会话文件的身份、大小、修改时间，以及文件头、首条用户消息和最新名称的位置。索引只保存位置和文件元数据。 [会话目录](../../internal/session/store.go) · [偏移索引](../../internal/session/index_cache.go)

暖缓存从 JSONL 读取所需的片段。索引缺失、损坏或会话文件发生变化时，Pigo 会重新扫描并尽力更新索引。JSONL 始终是恢复、分叉和导出的依据，备份会话时保留原始 JSONL 即可。列表扫描与恢复都只采用以换行结束的记录。 [列表扫描](../../internal/session/index.go) · [会话恢复](../../internal/session/journal.go) · [索引回归](../../internal/session/session_test.go)

## 与 Pi 的差异

| 行为 | Pigo | Pi |
| --- | --- | --- |
| 当前节点 | 用专门的 `root` ID，追加 `select` 持久化切换。 | 用 `null` 表示根。普通 `branch()` 更新内存中的 `leafId`，重开时索引从文件中的最后一条记录恢复 leaf。 |
| 编辑历史 | 用户消息及 Steering 消息都可回到父节点并返还草稿。导入的自定义消息按用户内容处理。 | 用户消息和独立的 `custom_message` 也会回到父节点并返还草稿。 |
| 分支摘要 | 找到原分支与切换目标的共同祖先，用固定指令总结从该位置之后离开的内容。 | 先计算共同祖先，主要总结从旧节点到共同祖先之间离开的记录。支持自定义摘要指令，扩展也能在 `session_before_tree` 取消切换或提供摘要。 |
| 复制与标签 | 复制所选的祖先链，并复制这些节点上仍然有效的标签。 | 创建独立会话时保存 `parentSession` 来源，并重新写入所复制路径上有效的标签。 |

Pi 的导航逻辑在 `AgentSession.navigateTree`，底层分支与复制在 `SessionManager`。对照时可先读导航如何计算目标位置，再读两边对祖先路径的读写。 [Pi 导航](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/agent-session.ts) · [Pi 会话树](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/session-manager.ts) · [Pi 分支摘要](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/compaction/branch-summarization.ts)

## 源码和测试

从 `TestNavigateTreeEditsUserMessageWithinSameSession` 看回到旧用户消息后的草稿和分支，再用 `TestRPCQueueModelAndMessageTreeOperations` 看 RPC 切换、摘要及分叉。 [会话树测试](../../internal/session/session_test.go) · [RPC 测试](../../internal/cli/rpc_test.go)

## 相关模块

[上下文编辑与 Pi 会话导入](context-edit.md) · [系统提示与工具定义快照](prompt-snapshots.md)
