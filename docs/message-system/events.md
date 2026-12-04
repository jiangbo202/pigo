# 事件驱动

[消息系统实现指南](../message-system.md)

## Pigo 如何实现

Agent 通过 `WithEventStream` 建立本次运行的有序事件流。每条事件带 `session_id`、`run_id` 和递增的 `seq`。有明确轮次或工具调用时，还可用 `turn_id` 和 `tool_call_id` 关联。观察者按顺序同步接收事件，处理速度会影响运行推进。CLI 把需要持久化的事件交给会话服务，再把事件送往终端、JSON、RPC 或 SDK。工具执行前先检查日志容量并写入 `tool_intent`，完成后记录结果，便于恢复时判断已知状态。 [事件流](../../internal/agent/events.go) · [Agent 循环](../../internal/agent/agent.go) · [CLI 分派](../../internal/cli/cli.go) · [会话持久化](../../internal/session/service.go)

一次调用工具再继续请求模型的正常流程如下。无工具调用时，`turn_completed` 紧跟 `turn_finished`。参数校验失败或审批拒绝可以直接产生工具结果，取消和错误也可能让某轮提前结束。

```text
run_started
  turn_started
  text_delta（零到多条）
  turn_finished（模型回复已完成，包含工具调用）
  tool_started → tool_finished（每个实际执行的工具）
  turn_completed（整轮已结束，包含工具结果）
  turn_started → … → turn_completed
run_finished
```

重试通过 `retry_scheduled` 告知原因、次数、上限和等待时间。压缩使用 `compaction_started` 与 `compaction_finished` 表示开始和结果，原因分为 `manual`、`threshold` 和 `overflow`。RPC 的 `run_finished` 表示本次运行结束，`session/idle` 表示会话已空闲且没有自动接续的任务。收到前者后，已排队的跟进仍可触发下一次运行；客户端可用 `pending_count` 识别剩余队列。待发送消息按会话隔离，切回原会话可继续处理其队列。SDK 的观察回调可以调用 `Close()` 取消运行，运行退出时释放会话资源。 [RPC 生命周期](../../internal/cli/rpc.go) · [运行事件用法](../usage.md#运行事件)

## 与 Pi 的差异

| 行为 | Pigo | Pi |
| --- | --- | --- |
| 消息粒度 | 用 `text_delta`、`turn_finished` 表达模型输出，用 `tool_finished` 表达工具结果。 | 有 `message_start`、`message_update` 和 `message_end`，用户、助手和工具结果都能走消息事件。 |
| 轮次结束 | `turn_finished` 先于工具执行，`turn_completed` 才是整轮结束并携带结果。 | `turn_end` 在助手和工具结果消息之后发布，语义接近 Pigo 的 `turn_completed`。 |
| 工具事件 | Agent 循环顺序执行工具，公开开始和完成事件。 | 另有 `tool_execution_update`，支持工具进度，配置为并行执行时可按完成顺序交错出现。 |
| 运行结束与空闲 | Agent 发出 `run_finished`，RPC 会话随后可能接续队列，或另发 `session/idle`。 | `agent_end` 是 Agent 的最后一条运行事件，空闲状态要等异步订阅者结束。 |
| 订阅与拦截 | 终端、JSON、RPC 和 SDK 观察运行事件。审批回调与 Bash 审批规则有独立入口。 | 另有扩展钩子，例如 `context`、`tool_call` 和 `tool_result`，可按钩子契约修改内容或拦截调用。 |
| 重试与压缩 | `retry_scheduled` 报告计划重试，最终状态由运行事件报告。压缩事件也进入统一事件流。 | 会话层分别提供 `auto_retry_start/end` 和 `compaction_start/end` 等事件。 |

阅读 Pi 时，先区分 Agent Core 的观察事件和 Coding Agent 的扩展钩子。两层有名称或时机相近的事件，扩展钩子还可能影响后续流程。 [Pi Agent 事件类型](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/agent/src/types.ts) · [Pi 会话事件](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/agent-session.ts) · [Pi 扩展钩子](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/docs/extensions.md)

## 源码和测试

从 `TestModeParity` 核对模型回复、工具完成和整轮完成的事件顺序，再用 `TestRPCFollowUpAllDelivery` 看队列如何影响会话空闲。 [运行事件测试](../../internal/cli/stage4_test.go) · [RPC 测试](../../internal/cli/rpc_test.go)

## 相关模块

[工具结果的图片与结构化详情](tool-results.md) · [会话树](session-tree.md)
