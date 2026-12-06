# Pigo 当前架构

Pigo 用一个 Go module 提供终端编程助手、stdio RPC 和 Go SDK。交互终端、单次命令和 JSON 输出由同一个 CLI 入口处理。RPC 客户端和进程内 SDK 也会进入同一套任务运行与会话逻辑。

## 模块与协作

`internal/` 有八个运行时模块。`cmd/pigo` 注册默认模型供应商并启动 CLI，`sdk/` 供 Go 应用嵌入。`internal/release` 负责构建和归档安装包。

```mermaid
flowchart TD
    Terminal["终端交互 / 单次命令 / JSON"] --> CLI["cli · 入口与装配"]
    RPC["外部客户端"] -->|stdio RPC| CLI
    GoApp["Go 应用"] --> SDK["sdk · 进程内嵌入"] --> CLI

    CLI -->|读取设置与指令| Config["config · 配置、凭据与工作区信任"]
    CLI -->|发现资源| Resources["resources · 包、Skill、模板与主题"]
    CLI -->|注册已授权的扩展工具| Extensions["extensions · 子进程扩展宿主"]
    CLI <-->|启动任务、接收运行事件| Session["session · 会话与上下文"]

    Session <-->|启动任务、准备每轮上下文、记录事件| Agent["agent · 模型与工具循环"]
    Session -->|读写| Journal[("本地 JSONL 会话")]
    Session -->|文件工具执行前| Changes[("私有文件检查点")]
    Agent <-->|请求、文本与工具调用| Model["model · 模型目录与协议适配"]
    Model <-->|流式 API| Provider["云端模型或本地端点"]

    Agent <-->|调用与执行结果| Tools["tools · 工具注册、校验与执行"]
    Tools --> Files["工作区文件与 Shell"]
    Tools -->|调用扩展工具| Extensions
    Extensions <-->|stdio JSONL| Process["外部扩展进程"]
```

| 模块 | 负责什么 |
| --- | --- |
| [`cli`](https://github.com/jiangbo202/pigo/tree/main/internal/cli) | Cobra 处理命令与参数，Bubble Tea 处理终端交互。装配任务，将运行事件转成终端输出、JSON 或 RPC 通知。 |
| [`agent`](https://github.com/jiangbo202/pigo/tree/main/internal/agent) | 串联模型请求、工具审批与执行，处理取消、Steering 和任务预算。 |
| [`model`](https://github.com/jiangbo202/pigo/tree/main/internal/model) | 记录供应商和模型能力，适配请求格式、流式回复、工具调用与用量。CLI 和 SDK 共用自定义供应商的协议客户端构造逻辑。 |
| [`session`](https://github.com/jiangbo202/pigo/tree/main/internal/session) | 组装每轮上下文、保存提示快照、记录运行事件和恢复分支。会话列表使用可重建的偏移索引。持久会话另存文件修改前后的内容，供审查和撤销。 |
| [`tools`](https://github.com/jiangbo202/pigo/tree/main/internal/tools) | 注册 `read`、`edit`、`write`、`bash` 等工具，检查参数、路径和权限，返回执行结果。Linux 隔离档位通过 Bubblewrap 执行 Shell。 |
| [`config`](https://github.com/jiangbo202/pigo/tree/main/internal/config) | 合并用户设置、可信项目设置、环境变量和命令行覆盖，读取凭据和 `AGENTS.md` 等指令。 |
| [`resources`](https://github.com/jiangbo202/pigo/tree/main/internal/resources) | 发现 Skill、模板和主题，校验、安装和启用本地或远程扩展包。 |
| [`extensions`](https://github.com/jiangbo202/pigo/tree/main/internal/extensions) | 校验扩展清单，握手后把扩展工具注册到工具表，并通过子进程处理工具调用。 |

## 入口与兼容性

- CLI 装配模型、工作区和工具。会话层为 Agent 接入上下文准备、溢出恢复和事件落盘。各入口保留自己的交互策略。终端负责草稿和快捷键，RPC 负责按会话排队和发布通知，SDK 宿主可传入工具、命令、审批和观察回调。 [运行入口](../internal/cli/cli.go) · [会话服务](../internal/session/service.go) · [SDK](../sdk/sdk.go)
- 兼容端点的 `maxTokensField` 和 `omitStreamUsage` 在 CLI 和 SDK 中由同一构造函数解释。SDK 可继续注入 `Provider`、`Client` 和目录发现回调。 [客户端构造](../internal/model/provider/configured.go)
- SDK 复用 Agent 每轮的补充指令入口。自动跟进在同一会话里发起新运行，整批运行共用一次 `Prompt` 的上下文和空闲等待。 [SDK 嵌入入口](../internal/cli/embedded.go) · [SDK 队列](sdk.md#在运行中发送消息)
- JSONL 保存会话内容和分支位置，偏移索引用于加速列表。RPC 的运行文本与近期事件保存在进程内，供客户端断线重连。进程重启后的恢复使用 JSONL。 [会话索引](message-system/session-tree.md#会话列表与索引) · [RPC 重连](message-system/events.md#rpc-断线重连)

## 改代码并跑测试的时序

下面以开启会话持久化的终端交互为例。修改文件和运行 Shell 前，Pigo 按当前权限决定是否需要确认。模型会根据工具结果决定继续读取、修改或测试，也可能直接结束任务。

```mermaid
sequenceDiagram
    actor User as 用户
    participant CLI as 终端与 CLI
    participant Agent as Agent
    participant Session as 会话
    participant Model as 模型适配器与供应商
    participant Tools as 工具与工作区

    User->>CLI: 修复失败的测试并重新运行
    CLI->>Session: 打开会话并记录用户消息
    CLI->>Session: 装配会话回调并启动任务
    Session->>Agent: 运行模型与工具循环
    loop 每一轮模型请求
        Agent->>Session: 通过回调取得当前分支上下文
        Note over Session,Model: 接近预算时，会话可调用模型压缩旧历史
        Session-->>Agent: 返回上下文
        Agent->>Session: 按需记录提示与工具定义快照
        Agent->>Model: 发送上下文与可用工具定义
        Model-->>Agent: 流式文本，可能附带工具调用
        Agent-->>CLI: 返回文本事件
        Agent->>Session: 记录模型消息
        opt 模型请求调用工具
            loop 每个工具调用
                Agent->>Tools: 校验参数和权限，准备操作
                Tools-->>Agent: 返回预览或拒绝原因
                opt 需要用户确认
                    Agent->>CLI: 请求批准
                    CLI->>User: 显示修改或命令预览
                    User-->>CLI: 批准或拒绝
                    CLI-->>Agent: 返回决定
                end
                alt 校验通过且已授权
                    Agent->>Session: 执行前记录工具意图
                    opt 持久会话中的内置文件写入
                        Agent->>Session: 保存文件改动检查点
                    end
                    Agent->>Tools: 读取文件、修改代码或运行测试
                    Tools-->>Agent: 返回输出、退出状态或错误
                else 校验失败或未获授权
                    Note over Agent,Tools: 跳过执行，生成失败或拒绝结果
                end
                Agent->>Session: 保存工具结果，供下一轮使用
                Agent-->>CLI: 返回工具状态与结果事件
            end
        end
    end
    Agent->>Session: 记录任务结束状态
    Agent-->>CLI: 返回结束事件
    CLI-->>User: 显示最终回复和运行统计
```

工具审批、执行和结果回传位于 [Agent 循环](https://github.com/jiangbo202/pigo/blob/main/internal/agent/agent.go)。[会话服务](https://github.com/jiangbo202/pigo/blob/main/internal/session/service.go)负责持久化。退出后可用 `/resume` 恢复当前分支，已完成的工具调用沿用记录结果。

文件检查点使用会话、运行和工具调用 ID 关联已落盘的工具结果。持久会话在写入前保存快照，因此可以在进程中断后检查结果未知的改动。用户可先查看 diff，再明确授权撤销。撤销时重新核对文件内容和权限。检查点保存在 JSONL 旁边的 `.jsonl.changes` 目录，仅供本地审查和恢复。 [检查点实现](../internal/session/changes.go) · [撤销入口](../internal/cli/session_changes.go)
