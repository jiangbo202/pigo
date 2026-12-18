# 变更记录

## 未发布

- 全屏模式调整窗口大小时保留当前阅读位置。全屏和普通模式流式刷新时复用已排版的历史行，减少长会话的刷新耗时和内存分配。
- 修复 `/tree` 选中当前叶节点的用户消息时无法将其带回编辑器的问题。切换分支时，摘要只涵盖离开当前上下文的内容。 [会话操作](usage.md#在终端里工作)
- 新增 `/changes` 和 `/undo`，以及对应的 `pigo session changes`、`pigo session undo`。持久会话会在 `edit` 和 `write` 执行前保存私有文件检查点。恢复单项改动前先核对文件内容和权限。 [改动审查与撤销](usage.md#审查和撤销改动)
- 新增 `review`、`read-only` 和 Linux `isolated` 三种 `--permissions` 档位。Linux 隔离模式使用 Bubblewrap 运行 Shell。 [权限档位](usage.md#权限档位)
- 新增 `pigo doctor`，可检查本地配置与凭据状态，输出脱敏 JSON，并按需探测已授权的扩展。交互任务结束时显示状态、工具统计、耗时和可用的用量估算。 [本地诊断](usage.md#本地诊断)
- 新增候选二进制可靠性验收，覆盖带中文路径的 Git 工作区、进程中断、会话恢复、撤销冲突和只读权限。 [兼容性回归](testing.md#兼容性回归)
- 新增 `pigo update`，通过 Go 将当前二进制更新到最新正式标签，加 `--main` 可跟随 GitHub 主分支。更新会跳过相同或更旧的版本。 [更新指南](install.md#更新-pigo)
- CLI 和 Go SDK 共用自定义模型客户端的构造逻辑，两者都应用兼容端点的 token 字段和流式用量设置。SDK 新增可通过 `errors.As` 获取的 `RunError`。
- Go SDK 新增 `Session.Snapshot()` 和 `Session.WaitIdle(ctx)`，宿主可以读取运行中状态并等待取消后的清理完成。
- Go SDK 新增 `Session.Steer(text)` 和 `Session.FollowUp(text)`，可补充当前任务的指令或排队自动跟进。`WaitIdle(ctx)` 会等待自动跟进完成。 [Go SDK 指南](sdk.md)
- RPC 客户端可以请求当前运行的分轮文本，并从快照序号接续事件。
- 会话列表使用可重建的偏移索引，RPC 列表按当前工作目录查找。会话复制与导入共用校验及落盘逻辑。
- 终端先显示当前目录的文件候选，再后台补充跨目录结果。普通模式显示候选菜单和工具审批，并复用已排版的历史。
- 自动加载扩展时最多并行探测四个包，并按原顺序注册工具。调试日志记录每个扩展的探测耗时。
- 可执行扩展可选择接收会话上下文并报告工具进度。终端新增 `/extension-tasks`，可浏览当前会话的扩展任务和详情。扩展完成消息支持追加、在下一轮推理投递或在空闲时唤醒会话。 [扩展协议](extensions/protocol-v1.md)
- CLI 新增 `--read-only`，用于限制模型工具权限，包括独立 RPC 子会话。
