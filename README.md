<p align="center">
  <img src="docs/assets/pigo-gopher.png" alt="Go Gopher 抱着 Pigo 终端提示符" width="112" height="112">
</p>

<h1 align="center">Pigo</h1>

<p align="center">
  <strong>用 Go 编写的 AI Agent 工具集</strong><br>
  提供统一的 LLM 接口、Agent 循环、终端界面和编程助手 CLI。
</p>

<p align="center">
  <a href="https://github.com/jiangbo202/pigo/releases"><img alt="GitHub Releases" src="https://img.shields.io/badge/Releases-download-0E7490?style=flat-square"></a>
  <a href="docs/install.md#go-install"><img alt="Go" src="https://img.shields.io/badge/built%20with-Go-0369A1?style=flat-square&amp;logo=go&amp;logoColor=white"></a>
  <a href="LICENSE"><img alt="MIT License" src="https://img.shields.io/badge/license-MIT-6D28D9?style=flat-square"></a>
</p>

<p align="center">
  <a href="docs/install.md">安装</a> ·
  <a href="docs/usage.md">使用指南</a> ·
  <a href="docs/sdk.md">Go SDK</a> ·
  <a href="docs/extensions.md">扩展</a> ·
  <a href="docs/README.en.md">English</a>
</p>

## 快速开始

1. 从 [GitHub Releases](https://github.com/jiangbo202/pigo/releases) 下载预编译包。macOS Apple Silicon 和 Linux x86-64 可直接安装，**无需 Go**。 [安装与校验指南](docs/install.md)
2. 在项目目录启动 Pigo。

   ```sh
   cd /path/to/project
   pigo --permissions review
   ```
3. 输入 `/login` 设置 API Key 或登录 ChatGPT，再用 `/model` 选模型。可以先问「这个项目的入口在哪里，怎样运行测试？」

已有 Go 环境也可以用 `go install`。 [Go 安装与源码构建](docs/install.md#go-install)

## 主要能力

| 能力 | 可以做什么 |
| --- | --- |
| **终端交互** | 流式显示 Markdown，用 `@` 引用文件或附带图片。运行时可以补充指令，也可以排队等当前任务结束后发送。 |
| **会话恢复** | 用 `/resume` 继续任务，用 `/tree` 浏览分支。支持上下文压缩和 JSONL、HTML 导出。 |
| **改动审查** | 用 `/changes` 查看内置文件工具的改动，用 `/undo` 撤销选中的单项改动。 |
| **模型与集成** | 连接托管供应商或兼容的本地端点，通过 CLI、stdio RPC 或 Go SDK 接入。 |
| **本地诊断** | 用 `pigo doctor` 检查模型凭据、会话目录和扩展，用 `pigo doctor --json` 生成脱敏报告。 |

> 想在执行 Shell 或修改文件前确认，使用 `--permissions review`。省略权限档位时仍使用已有设置和 CLI 默认权限。 [权限档位](docs/usage.md#权限档位)

## 在终端里工作

- **找文件**　输入 `@cfg` 可以找到 `config.go`。Pigo 先显示当前目录的匹配项，再分批补充子目录中的结果。用 ↑ / ↓ 选中条目，按 Enter 或 Tab 进入目录或插入文件。新结果到达时会保留你的选择。
- **排队发送**　任务运行时，按 Enter 补充指令，按 Alt+Enter 排队。带文件引用或图片的消息会自动排队。Pigo 在实际发送时读取文件，所以排队期间保存的修改也会发给模型。
- **查看压缩位置**　手动运行 `/compact` 或触发自动压缩后，`Context compacted` 标记表示模型开始使用早期消息的摘要。你仍可翻阅原文，恢复会话后也能看到标记。
- **断开后继续**　终端断开时，Pigo 会取消当前任务，清理正在运行的 Bash 进程组并记录中断状态。回到同一项目目录启动 Pigo，用 `/resume` 选择已保存的会话继续。

使用 ChatGPT 登录时，如果你在令牌刷新期间取消操作，Pigo 会等待刷新请求结束，收到新凭据后先保存再返回。 [终端使用指南](docs/usage.md#在终端里工作) · [近期变更](docs/CHANGELOG.md#未发布)

## 扩展

和 Pi 一样，Pigo 区分**扩展包（Package）**和**扩展（Extension）**。

- **Package** 是安装和发布的单位，由 `package.json` 声明。一个包可以包含扩展、Skill、提示模板或主题。用 `pigo package install` 从本地目录或 GitHub Release 安装，安装后默认启用。
- **Extension** 是 Pigo 加载的运行时组件，由 `extension.json` 声明。Pi 在进程内加载 TypeScript／JavaScript 扩展，支持生命周期钩子、自定义命令和界面。Pigo 的可执行工具扩展通过 **stdio JSONL v1** 与子进程通信，可用 Go、Python 等语言编写。

**Web Access** 是一个包，内含一个扩展，向模型提供 `web-access__search` 工具。**Project Checks** 也是一个包，其功能由项目检查 Skill 和报告模板提供。两个包都在独立仓库发布。 [pigo-extensions 扩展仓库](https://github.com/jiangbo202/pigo-extensions) · [各包安装命令](docs/extensions.md#安装扩展) · [扩展开发指南](docs/extensions.md#开发和分发)

**Subagents** 是独立安装的可选扩展，提供只读子代理和后台工作流。Pigo 的对话、内置工具、会话和其他扩展可以独立使用。 [Subagents 用法](docs/extensions.md#subagents-可选扩展)

**Pigo Memory** 是可选扩展，提供跨会话的项目笔记、主题页和自动复盘。 [Pigo Memory 用法](docs/extensions.md#pigo-memory-可选扩展)

## 文档与贡献

[文档索引](docs/README.md) · [架构与任务时序](docs/architecture.md) · [开发与贡献](docs/development.md) · [变更记录](docs/CHANGELOG.md)

Pigo 采用 MIT 许可，交互和架构参考了 Pi。 [LICENSE](LICENSE) · [第三方许可与来源](docs/THIRD_PARTY_NOTICES.md) · [安全问题报告](docs/SECURITY.md)

页首标识将 Renée French 设计的 Go Gopher 与 Pigo 终端提示符结合，插图按 CC BY 4.0 提供。 [Go Gopher 原作说明](https://go.dev/blog/gopher) · [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)
