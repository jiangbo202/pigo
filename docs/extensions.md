# Pigo 扩展开发指南

一个扩展包可以提供工具、Skill、提示模板或主题。可执行工具通过 **子进程工具协议 v1** 接入，Go、Python 等语言都可使用。 [文档索引](README.md)

## 安装扩展

从下表选择需要的包，复制对应命令即可安装或升级。版本号对应 [pigo-extensions 的公开 Release](https://github.com/jiangbo202/pigo-extensions/releases)。默认安装到用户目录，启用该版本并授权包内的可执行工具。只想先安装时，在命令末尾加 `--enable=false`。

| 扩展包 | 用途 | 安装命令 |
| --- | --- | --- |
| [Web Access](https://github.com/jiangbo202/pigo-extensions/tree/main/web-access) | 搜索公开网页 | `pigo package install github:jiangbo202/pigo-extensions/web-access@1.0.1` |
| [Project Checks](https://github.com/jiangbo202/pigo-extensions/tree/main/project-checks) | 查找项目检查命令、复现失败并整理报告 | `pigo package install github:jiangbo202/pigo-extensions/project-checks@1.0.1` |
| [MCP Adapter](https://github.com/jiangbo202/pigo-extensions/tree/main/mcp-adapter) | 连接已授权的 MCP 工具 | `pigo package install github:jiangbo202/pigo-extensions/mcp-adapter@1.0.0` |
| [Subagents](https://github.com/jiangbo202/pigo-extensions/tree/main/subagents) | 委派只读任务和后台工作流 | `pigo package install github:jiangbo202/pigo-extensions/subagents@1.2.0` |
| [Pigo Memory](https://github.com/jiangbo202/pigo-extensions/tree/main/pigo-memory) | 管理项目笔记和会话复盘 | `pigo package install github:jiangbo202/pigo-extensions/pigo-memory@1.0.0` |
| [Pigo Compose](https://github.com/jiangbo202/pigo-extensions/tree/main/pigo-compose) | 检查 Compose 服务、日志和联通性 | `pigo package install github:jiangbo202/pigo-extensions/pigo-compose@0.2.0` |
| [Pigo Kube](https://github.com/jiangbo202/pigo-extensions/tree/main/pigo-kube) | 排查 Kubernetes 发版和 Flux 同步 | `pigo package install github:jiangbo202/pigo-extensions/pigo-kube@1.1.0` |

用 `pigo package list` 确认所选版本显示为 `active`，用 `pigo --resources` 检查实际加载的资源。例如，Project Checks 提供 `project-checks` Skill 和 `project-check-report` 模板。要手动启用或停用，分别运行 `pigo package enable ID@VERSION` 和 `pigo package disable ID`，将占位符替换为上表中的包 ID 和版本号。

GitHub 安装无需 Git 或 Go。Pigo 优先下载与自身操作系统和架构匹配的归档，没有匹配项时尝试通用归档。Project Checks 使用通用归档。其他包的运行依赖和配置见表中各包的说明。

### 本地安装

本地安装需要包含 `package.json` 的包目录。例如，在 **Pigo 源码根目录**运行以下命令安装随附示例。示例工具使用 Python 3。

```sh
pigo package install ./examples/essentials
```

### Web Access 的运行环境

Web Access 的发行包自带预编译的 Go 搜索程序，无需安装 Python 或 Go。搜索词和查询目标会发送给 Exa 托管的 MCP 服务，无需 Exa API Key。只提交可公开的信息。

支持 macOS 和 Linux 的 x86-64、ARM64。若提示 `no package for`，请核对对应版本的 `SHA256SUMS` 和平台归档。例如，在 Apple Silicon 上运行 x86-64 版 Pigo 时，安装器会选择 `darwin_amd64`。

### Subagents 可选扩展

Pigo 的对话、内置工具、会话恢复和其他扩展可以独立使用。需要只读子代理、并行或后台工作流时，在用户范围安装 `subagents`。旧版 Subagents 1.0.0 需要独立模型配置。Subagents 1.2.0 搭配 Pigo v0.1.11 或更新版本时，新建、重试和续跑后台任务会自动启动 worker。同一用户配置目录共用一个 worker，队列空闲 30 秒后自动退出。前台委派和查询状态不会启动它。旧版本仍需手动启动。安装和配置步骤见扩展仓库。 [Subagents 安装与验证](https://github.com/jiangbo202/pigo-extensions/tree/main/subagents)

Pigo v0.1.10 或更新版本搭配 Subagents 1.1.0 或更新版本时，默认沿用当前模型、推理档位、快速模式和登录，无需再次登录。子进程在临时目录中只读运行，使用独立会话，不加载主会话的指令、扩展或工具授权。可以用 `model` 或角色配置指定其他模型。

已有 `~/.pigo/agent/subagents.json` 指定了 `agentDir` 时，默认继续使用独立登录。要复用主登录，保留该目录并添加 `"inheritModel": true`，确保 `pigo` 指向新版程序。要单独登录，使用独立的 `agentDir` 并设置 `"inheritModel": false`。配置文件权限应为 `600`。

保存的 API Key 和 ChatGPT 登录使用主配置的凭据文件。仅通过环境变量或密码管理器命令获得的密钥由主进程用于当前模型，相关后台任务完成前请保持主进程运行。

在支持任务接口的 Pigo 中，输入 `/extension-tasks` 可查看当前会话的扩展任务，按 Enter 查看任务详情。后台完成消息默认在当前工具批次结束后进入同一次运行的下一轮模型请求，或在空闲时启动跟进。可在 `subagents.json` 中用 `completionDelivery` 改为等待当前运行结束、只追加消息或只显示任务状态。 [交互用法](usage.md#可选的后台扩展任务) · [宿主协议](extensions/protocol-v1.md#完成消息)

运行 `pigo package disable subagents` 可以停用该包。另行启动的 worker 由启动它的终端管理，可在该终端按 Ctrl+C 停止。

### Pigo Memory 可选扩展

按[安装扩展](#安装扩展)中的命令安装并启用 Pigo Memory，然后照常启动终端或 RPC 会话。持久会话累计三个成功请求后可以自动触发一次复盘。

复盘用当前配置的模型查看有限的历史片段和已有笔记，建议保存在用户配置目录内。用 `pigo-memory__reviews` 查询建议和出处。自动复盘随包启用，启动时自动注入笔记则需要先信任项目，再明确选定笔记。用 `pigo package disable pigo-memory` 停止后续复盘。 [日常用法](usage.md#可选的项目记忆) · [后台复盘协议](extensions/protocol-v1.md#会话后台复盘)

## 开发和分发

功能优先通过现有扩展接口实现。工具行为、工作流规则和业务数据由扩展负责。需要由宿主协调的权限检查、会话访问和模型调度通过通用接口提供。

- [开发第一个扩展](extensions/quickstart.md) 用 Python 编写工具、生成清单并本地安装。
- [子进程工具协议 v1](extensions/protocol-v1.md) 说明 JSONL 握手、工具调用、取消、项目参考、后台复盘、进度和会话任务。
- [发布扩展包](extensions/publishing.md) 说明如何打包到 GitHub Release，供用户按版本安装。
- [随包示例](../examples/essentials/package.json) 提供可直接安装的工具、Skill、模板和主题。

## Bash 审批示例

在 Pigo 源码目录安装 [示例包](../examples/bash-approval/package.json)，然后启动 Pigo。

```sh
pigo package install ./examples/bash-approval
pigo
```

模型请求的 Bash 命令匹配 `sudo` 或示例列出的递归删除写法时，终端会显示命令预览并等待确认。按 `y` 执行，按 `n` 或 `Enter` 拒绝。打印和 JSON 模式会拒绝需要确认的调用。规则对模型提交的命令文本做正则匹配，无法全面识别命令实际执行的操作。可以根据 [清单格式](extensions/protocol-v1.md#bash-审批清单) 修改规则。停用示例用 `pigo package disable bash-approval`。
