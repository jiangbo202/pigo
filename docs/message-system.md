# Pigo 消息系统实现指南

这篇指南从一次任务的消息流出发，介绍上下文编辑、系统提示与工具定义快照、工具结果、事件驱动和会话树。Pi 对照使用工作区里的 `pi/`，参考提交为 `ee51e4a72`。

## 先看消息流

终端、单次提示、JSON 模式、RPC 和 Go SDK 共用任务入口。CLI 组装系统提示和工具表，会话层为 Agent 接入每轮上下文准备、提示快照和事件落盘。Agent 负责请求模型并调度工具。每次模型请求前，会话层沿当前分支取历史，应用压缩和编辑，再交给供应商适配器编码。

```mermaid
flowchart LR
    Input["终端 / RPC / SDK"] --> CLI["CLI 组装提示和工具表"]
    CLI --> Journal["JSONL 会话记录"]
    Journal --> Projection["当前分支的模型上下文"]
    Projection --> Adapter["供应商适配器"]
    Adapter --> Model["模型"]
    Model --> Agent["Agent 处理回复和工具调用"]
    Agent --> Journal
```

阅读时可以对照三种表示。JSONL 是追加式原始记录，`Journal.Messages` 和 `Context.Prepare` 生成模型可见的投影，供应商适配器负责最终请求格式。终端历史和 HTML 导出读取当前分支的原始记录，因此也能呈现已被压缩或从模型上下文隐藏的旧消息。 [任务入口](../internal/cli/cli.go) · [Agent 循环](../internal/agent/agent.go) · [会话服务](../internal/session/service.go) · [HTML 导出](../internal/session/html.go)

## 模块索引

- [上下文编辑与 Pi 会话导入](message-system/context-edit.md) 了解分支内的消息替换、工具调用配对和 Pi 会话导入。
- [系统提示与工具定义快照](message-system/prompt-snapshots.md) 了解系统提示和工具定义如何记录、恢复和脱敏。
- [工具结果的图片与结构化详情](message-system/tool-results.md) 查看工具图片、结构化详情以及不同供应商的请求格式。
- [事件驱动](message-system/events.md) 查看 Agent 事件顺序、重试与压缩通知，以及 RPC 空闲状态和断线重连。
- [会话树](message-system/session-tree.md) 查看分支切换、草稿恢复、摘要、会话复制和列表索引。

## 运行回归测试

在 Pigo Go 模块目录运行下列测试即可复现上述链路，供应商测试使用本地模拟服务。

```sh
go test ./internal/session ./internal/cli ./internal/extensions ./internal/model/...
```
