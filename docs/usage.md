# 使用 Pigo

在目标项目目录运行 `pigo`。输入 `/login` 配置 API Key 或登录 ChatGPT，再用 `/model` 选择模型。 [安装指南](install.md) · [文档索引](README.md)

## 在终端里工作

| 想做什么 | 入口 |
| --- | --- |
| 查看交互命令和 CLI 参数 | 交互中输入 `/help`，或运行 `pigo --help` |
| 引用项目文件 | 用 `@` 选择文件，Pigo 在发送时读取文件快照 |
| 在任务运行中补充指令 | 按 Enter 发送 Steering |
| 排队等当前任务完成后再发送 | 按 Alt+Enter |
| 继续之前的任务 | 用 `/resume` 选择会话，或在原目录运行 `pigo --continue` |
| 浏览分支或手动压缩旧历史 | 使用 `/tree` 或 `/compact` |
| 配置本地模型或查看设置来源 | 运行 `pigo model add --help` 或 `pigo config show` |

交互中，未预先授权的文件修改和模型 Shell 调用需要确认。已有会话按工作目录保存在 `~/.pigo/agent/sessions/`。要临时运行，可加 `--no-session`。

每次任务默认没有固定的模型请求轮数上限，`pigo --show-config` 中的 `limits.turns = 0` 表示使用这个默认值。需要限制轮数时，可在 `settings.json` 的 `limits` 对象中把 `turns` 设为 1 到 64 之间的整数。任务时长、工具调用次数和输出大小各有独立上限。

## 从脚本和程序调用

用 `-p` 运行单次提示。加 `--mode json` 时，每行输出一个 JSON 事件。

```sh
pigo -p '解释当前项目的目录结构'
pigo --mode json --no-session -p '用一句话介绍 Pigo'
```

可通过 stdio RPC 管理运行与会话，或通过 Go SDK 在程序内使用 Pigo。 [RPC 客户端示例](../examples/rpc_client.py) · [架构与任务时序](architecture.md)
