# 工具结果的图片与结构化详情

[消息系统实现指南](../message-system.md)

## Pigo 如何实现

工具返回 `model.Outcome`。除 `status`、`output`、退出码及耗时等字段，还可以返回 `images` 和任意 JSON 值类型的 `details`。图片支持 PNG/JPEG，单次最多 4 张，解码后合计最多 1 MiB。详情最多 64 KiB。Agent 将无效或超限的载荷记为失败结果。独立扩展使用 `media_type` 和 Base64 `data` 返回图片，通过 Go SDK 注册的工具可直接构造 `sdk.Image`。 [结果模型](../../internal/model/model.go) · [载荷校验](../../internal/model/tool_result.go) · [扩展协议](../extensions/protocol-v1.md) · [Go SDK](../../sdk/sdk.go)

内置 `read` 用同一条结果链路读取工作区里的 PNG、JPEG、WebP、GIF 和 BMP。原文件最多 16 MiB，复用附件处理转成符合工具结果限制的 PNG 或 JPEG。`output` 带有实际命中的工作区相对路径，`images` 携带对应的图片。文本读取继续使用原有的行号范围和大小限制。 [文件读取](../../internal/tools/files.go) · [附件图片处理](../../internal/model/image.go)

会话中的 `tool_result` 记录通过 `tool_call_id` 指向助手发出的调用。早期 Pigo 导入的工具图片可能保存在同一记录的附加消息中，投影时会归入对应工具结果。终端历史和 HTML 导出支持查看图片。JSON 和 RPC 的 `tool_finished` 事件携带图片和详情，`turn_completed.tool_results` 保留结果摘要及详情。RPC 的历史消息列表提供图片数量和详情。 [会话投影](../../internal/session/service.go) · [终端历史](../../internal/cli/transcript.go) · [事件编码](../../internal/cli/runtime.go)

## 与 Pi 的差异

Pi 的工具消息将文字和图片按顺序放进 `content[]`，并带有可选 `details` 和 `isError`。Pigo 沿用 `output` 字符串和多种 `status`，图片单独放在 `images`。导入时保留文字、图片、详情及调用关联，文字与图片在 Pi 消息中的交错顺序会折叠为文本和图片列表。发送给模型的文字沿用 Pigo 原有的结果 JSON 格式。两者的详情都可用于宿主逻辑；Pigo 扩展需要让模型理解的文字应放进 `output`。 [Pi 工具消息类型](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/ai/src/types.ts) · [Pigo 文本编码](../../internal/model/tool_result.go)

| 供应商协议 | 图片如何发送 |
| --- | --- |
| Responses | Pigo 和 Pi 都可把文本与图片作为 `function_call_output.output` 的多模态内容。 |
| Anthropic Messages | 成功时，图片放在对应 `tool_result` 内。失败时，结果本身用文本，图片紧跟在整批工具结果之后。两者都采用这个顺序。 |
| Chat Completions | 两者都先发送整批 `role: tool` 的文本结果，再在同一批次之后补发带图片的用户消息。Pigo 给每组图片加上工具名称和调用 ID，Pi 还会按供应商兼容选项决定是否插入一条助手消息。 |
| 纯文本模型 | Pigo 保留结果文字和图片省略提示，从请求中去掉图片字节。已保存的结果仍带图片。 |

补发用户消息是供应商请求的编码方式。查看 Pigo 会话文件时，图片仍在原工具结果下。 [Pigo Responses](../../internal/model/chatgpt/responses.go) · [Pigo Messages](../../internal/model/messages/client.go) · [Pigo Chat Completions](../../internal/model/chatcompletions/client.go) · [Pi Chat Completions](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/ai/src/api/openai-completions.ts)

## 源码和测试

对照供应商测试看三种请求体，也可以用扩展测试查看 JSONL 子进程怎样返回二进制图片和详情。 [Responses 测试](../../internal/model/chatgpt/chatgpt_test.go) · [Messages 测试](../../internal/model/messages/messages_test.go) · [Chat Completions 测试](../../internal/model/chatcompletions/tools_test.go) · [扩展测试](../../internal/extensions/extensions_test.go)

## 相关模块

[事件驱动](events.md)
