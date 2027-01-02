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

## 可选的宿主上下文

可执行扩展在清单中设置 `"hostContext": true` 后，兼容宿主会在模型发起的 `tool/call` 参数中附加 `host` 对象，包含 `workspace`（当前工作目录）、`model`（当前供应商和模型）及 `session_id`（当前会话 ID）。对于已授权并自动加载的包，宿主还可提供 `status_path`。宿主不会在该对象中传递凭据或会话内容。扩展应兼容旧版宿主省略 `host` 的情况。

扩展可在 `status_path` 原子写入包含 `queued`、`running` 和 `finished` 三个非负整数的 JSON 摘要。终端在对应会话中轮询并显示计数。该文件仅供显示。

### 项目参考上下文

可执行扩展在 `hostContext` 之外声明 `"projectContext": true` 后，兼容宿主可在正常握手之后发送 `context/project`。参数只有 `workspace`，为当前工作目录。响应 `result.text` 为 UTF-8 文本，无内容时返回空字符串。普通模型请求和 `/tree` 分支摘要可在可信工作区向已授权的扩展询问，等待最多 500 毫秒。返回失败或超时会略过这段内容，工具仍可注册。

各扩展合计最多提供 2048 字节。Pigo 会脱敏已知凭据，把内容作为历史参考加入模型请求。普通请求会将参考记录到提示快照的 `historical_project_reference` 段。分支摘要只总结离开当前上下文的分支，参考资料用于理解该分支。会话恢复使用当前选定的参考，历史快照只供检查。扩展应只提供用户已选择的内容，因为这段参考会发送给当前模型。

### 会话后台复盘

声明 `"sessionReview": true` 和 `"hostContext": true` 的可执行扩展，在安装并启用后，可在持久终端或 RPC 会话成功处理请求后收到后台复盘。扩展可用 `reviewMinTurns` 声明所需的最少成功轮数，范围是一到六，省略时为一轮。扩展自行决定何时跳过复盘。宿主每进程同时处理一个复盘，繁忙时会跳过本次触发。单次最多 30 秒，关闭交互宿主会取消正在执行的复盘。

`review/plan` 携带 `workspace`、`session_id`、专属 `review_path` 和最多六轮已完成的 `turns`。每轮有 `end_id` 和脱敏后的 `entries`，条目包含 `id`、`kind` 和 `text`。宿主仅提供有限的对话文本和工具状态。扩展可以返回空对象跳过，或提供 `instructions` 和 `input`，分别最多 2048 字节和 20 KiB。宿主用当前已配置的模型发出一次无工具请求，保留自身凭据，再通过 `review/finish` 将文本传回扩展。完成时扩展返回 `{"saved":true}`。模型失败或扩展退出不影响前台请求。`tool/call` 的宿主上下文也包含 `review_path`，供相同扩展查看复盘记录。

### 工具进度

当 `host.capabilities` 包含 `tool_progress`，扩展可在进行中的工具调用返回最终响应前，向 stdout 发送不带 `id` 的 JSONL 通知。

```json
{"method":"tool/progress","params":{"request_id":2,"text":"Running reviewer"}}
```

`request_id` 必须等于当前调用 ID。每次调用最多 64 条，每条文本最多 512 字节，使用无控制字符的单行文本。通知进入终端及 JSON、RPC 和 Go SDK 的 `tool_progress` 事件流，宿主为事件绑定会话、运行、工具与调用 ID。模型仍从最终工具结果取得输出。没有声明该能力的宿主只接收最终结果。

### 后台任务面板

对已授权并自动加载的扩展，`host.task_path` 提供一个单独的会话任务快照路径。扩展可原子写入最多 32 KiB、100 行任务记录的 JSON 数组。每条记录提供 `id`、`state`，以及可选的 `label` 和 `completed_at_ms`。ID 和状态使用与资源名相同的格式，标签最多 128 字节。完成时间使用 Unix 毫秒。

```json
[{"id":"task-1","state":"running","label":"Review project"}]
```

Pigo 的 `/extension-tasks` 面板展示当前会话的任务并更新状态。当前会话打开后完成的任务可在终端状态栏显示提示。扩展声明完成消息能力后，还可以通过快照请求向会话投递消息。

清单再声明 `"taskInspector": true` 后，用户可在面板中按 Enter 查看详情。宿主通过独立的 JSONL 请求发送 `task/inspect`，参数是 `session_id` 和 `task_id`。扩展应核对任务属于该会话并返回 `result.text`，上限 16 KiB。仅已授权且自动加载的扩展可收到请求。查看详情由用户发起，采用纯文本展示。

### 完成消息

支持完成消息的宿主会向声明 `"taskMessages": true` 的已授权自动加载扩展公布 `task_messages` 能力。完成的任务可在快照中同时提供 `completed_at_ms` 和 `delivery`。

| 投递方式 | 交互宿主行为 |
| --- | --- |
| `append` | 空闲后追加到会话，供后续提示使用。 |
| `follow_up` | 等当前运行结束后，追加消息并启动一轮跟进。空闲时可直接启动。 |
| `steer` | 宿主公布 `task_steering` 时可用。运行中在当前工具批次完成后投递到同一次运行的下一轮推理。空闲时可直接启动。 |

Pigo 使用扩展 ID、任务 ID 和状态生成消息，并在原会话中持久化去重。扩展可提供最多 512 字节的 `completion` 文本，附在该消息中。运行中的投递产生 `extension_received` 事件，可通过 `extension_message_id` 关联任务。取消运行后到下次主动发送提示前，完成消息只追加。单次输出和非交互 RPC 会话继续使用调用方主动查询。

宿主仅向已启用且通过激活校验、同时声明 `taskMessages` 与 `taskInspector` 的用户级安装包提供 `background_worker` 能力。扩展可在提交后台任务时启动独立进程，自行管理队列、单实例锁和空闲退出。后台进程不能依赖工具调用的临时目录或标准输入输出。

`host.capabilities` 中的 `child_session_rpc` 表示可以通过 Pigo 的 `--mode rpc` 运行独立子会话。扩展可以复用宿主的初始化、提示与运行事件，也可以用会话目录与会话 ID 恢复已有的子会话。`--read-only` 在工具注册与分派时限制模型工具权限，RPC 客户端无法通过确认流程授予额外权限。

用户范围安装、已授权且通过完整性校验的扩展可在清单声明 `hostContext: true` 和 `childModels: true`。支持该能力的 CLI 会附加 `child_model_profile`、`host.pigo`、`host.thinking` 和 `host.fast`（默认值可能省略）。子进程通过 `--model-profile` 指向用户包所属的主配置目录，另设 `--agent-dir`，仅限 `--read-only` 的 print 或 RPC 模式。共享范围包括模型目录、能力覆盖与登录。ChatGPT 刷新在原凭据文件锁内完成。

临时密钥场景下，`host.model_socket` 是主进程私有的 Unix 套接字路径。只向使用相同模型的子进程设置 `PIGO_CHILD_MODEL_SOCKET`。该接口只接受当前模型的推理请求，工具限于 read，最多输出 768 个 token。主进程退出后套接字失效。宿主上下文不包含密钥或令牌。
