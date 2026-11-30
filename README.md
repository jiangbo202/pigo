# Pigo

简体中文 · [English](docs/README.en.md)

Pigo 是用 Go 编写的终端编程助手。它能读取项目文件、编辑代码、运行测试，并在退出后恢复工作会话。

## 快速开始

1. 从已发布版本的 GitHub Releases 下载预编译包，**无需安装 Go**。发行目标为 macOS Apple Silicon 和 Linux x86-64。 [下载页面](https://github.com/jiangbo202/pigo/releases) · [安装与校验指南](docs/install.md)
2. 在目标项目目录运行 `pigo`。输入 `/login` 配置 API Key 或登录 ChatGPT，再用 `/model` 选择模型。
3. 发一条任务，例如「阅读这个项目，告诉我程序入口在哪里、怎样运行测试」。

已有 Go 环境的开发者也可以用 `go install`。 [Go 安装与源码构建](docs/install.md#go-install)

## 主要能力

- **终端工作流**。流式 Markdown，支持文件引用、图片附件、运行中补充指令与下一条任务排队。
- **可恢复的会话**。用 `/resume` 继续，用 `/tree` 浏览分支，支持上下文压缩和 JSONL、HTML 导出。
- **模型与集成**。支持多家供应商和本地端点，也可通过 CLI、stdio RPC 或 Go SDK 接入。

Pigo CLI 默认允许模型调用 Bash。内置文件修改工具在交互模式下仍按各自权限请求确认。 [日常使用与常用命令](docs/usage.md)

## 扩展

用 `pigo package install` 安装本地目录或 GitHub Release 中的扩展包，安装后默认启用。第三方可用 Go、Python 等语言实现工具，通过 **stdio JSONL v1** 接入 Pigo。 [安装与开发扩展](docs/extensions.md)

## 文档

[文档索引](docs/README.md) · [架构与任务时序](docs/architecture.md) · [开发与贡献](docs/development.md) · [变更记录](docs/CHANGELOG.md)

Pigo 采用 MIT 许可，交互和架构参考了 Pi。 [LICENSE](LICENSE) · [第三方许可与来源](docs/THIRD_PARTY_NOTICES.md) · [安全问题报告](docs/SECURITY.md)
