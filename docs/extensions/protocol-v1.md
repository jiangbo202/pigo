# 子进程工具协议 v1

[扩展开发指南](../extensions.md) · [最小示例](quickstart.md)

## 工具清单

在 `extension.json` 中用 `protocolMin` 和 `protocolMax` 声明支持的协议范围。Pigo 当前使用 v1。工具的 `permission` 支持 `read`、`write` 或 `bash`，宿主在调度前检查权限。`fields` 支持 `string`、`integer` 和 `boolean`。字符串的 `max` 是字符上限。整数必须提供 `max`，有效范围是 `1` 到 `max`。

## Bash 审批清单

仅提供 Bash 审批规则的扩展省略 `entry` 和 `tools`，改用 `bashApprovalPatterns` 声明 1 到 32 条 Go 正则表达式。Pigo 直接加载这些规则，无需运行子进程。任何已授权规则匹配内置 `bash` 工具的 `command` 文本时，Pigo 在执行前请求确认。无确认接口时，Pigo 拒绝该调用。规则只适用于模型调用内置 `bash` 工具，用户直接输入的 `!` 命令沿用直接执行方式。

## JSONL 请求和响应

Pigo 向扩展的标准输入写入请求，从标准输出读取响应。每行一个 JSON 对象，响应带上与请求相同的整数 `id`。标准输出留给协议消息。

| 方法 | 请求参数 | 响应 |
| --- | --- | --- |
| `initialize` | `protocol_version: 1` | `result` 包含 `protocol_version: 1` 和与清单一致的 `extension_id`。 |
| `tool/call` | `name` 是清单中的工具名，`arguments` 是参数对象。 | `result.status` 为 `ok` 或 `failed`，`result.output` 为工具输出文本。 |
| `cancel` | `request_id` 指向要取消的调用。 | 通知，停止工作并退出。 |
| `shutdown` | 无。 | 通知，退出子进程。 |

## 运行限制

握手成功后，模型侧的工具名是 `扩展ID__工具名`，例如 `text-utils__count_text`。每次工具调用都会启动一个新子进程并重新握手。进程使用临时工作目录、临时 `HOME` 和有限的环境变量。普通调用总时限为 15 秒，握手最多 2 秒。跨调用状态需要扩展自行保存。

Pigo 先处理通过 `--allow-extension` 显式指定的扩展，再处理自动加载的扩展。自动加载时最多同时探测四个扩展，并按资源目录的顺序注册工具。用 `--log-level debug` 可以查看每次探测的 `handshake_ms`，其中包含授权内容校验、进程启动、握手和退出的耗时。

工具结果可带 `images` 和 `details`。每张图片通过 `media_type`（`image/png` 或 `image/jpeg`）和 Base64 编码的 `data` 返回。单次结果最多 4 张图片，解码后合计最多 1 MiB。`details` 接受最多 64 KiB 的 JSON 值，供会话记录和事件消费者使用。需要让模型读取的信息放在 `output` 中。

单条响应帧最多 2 MiB。工具输出超过 16 KiB 时，Pigo 会截断文本并标记为已截断。
