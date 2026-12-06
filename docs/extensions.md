# Pigo 扩展开发指南

一个扩展包可以提供工具、Skill、提示模板或主题。可执行工具通过 **子进程工具协议 v1** 接入，Go、Python 等语言都可使用。 [文档索引](README.md)

## 安装扩展

```sh
pigo package install ./examples/essentials
pigo package install github:jiangbo202/pigo-extensions/web-access@1.1.0
```

本地安装从包目录读取清单。GitHub 安装要求对应版本已发布为公开 Release，无需安装 Git 或 Go。Pigo 优先下载与自身操作系统和架构匹配的归档，没有匹配项时使用通用归档。安装后默认启用该版本，并授权其可执行工具。

用 `pigo package list` 查看状态。加 `--enable=false` 可先安装、稍后通过 `pigo package enable ID@VERSION` 启用。要停用扩展包，运行 `pigo package disable ID`。

### Web Access 的运行环境

**`web-access@1.1.0` 自带预编译的 Go 程序，无需安装 Python 或 Go。** 搜索需要能访问 Exa 托管的 MCP 服务，无需 Exa API Key。旧版 `web-access@1.0.0` 使用系统的 `/usr/bin/python3`。

新版扩展提供 macOS 和 Linux 的 x86-64、ARM64 归档。通过 GitHub 安装时，请使用支持按平台选择扩展包的 Pigo。安装器按 Pigo 可执行文件的架构选择归档。如果报 `no package for`，请检查 Release 中是否有报错所列平台的归档。

### Subagents 可选扩展

Pigo 的对话、内置工具、会话恢复和其他扩展可以独立使用。需要只读子代理、并行或后台工作流时，在用户范围安装 `subagents`，为子代理准备独立的模型配置。后台工作流还需要运行扩展自带的 worker。安装和配置步骤见扩展仓库。 [Subagents 安装与验证](https://github.com/jiangbo202/pigo-extensions/tree/main/subagents)

在支持任务接口的 Pigo 中，输入 `/extension-tasks` 可查看当前会话的扩展任务，按 Enter 查看任务详情。后台完成消息默认在当前工具批次结束后进入同一次运行的下一轮模型请求，或在空闲时启动跟进。可在 `subagents.json` 中用 `completionDelivery` 改为等待当前运行结束、只追加消息或只显示任务状态。 [交互用法](usage.md#可选的后台扩展任务) · [宿主协议](extensions/protocol-v1.md#完成消息)

运行 `pigo package disable subagents` 可以停用该包。另行启动的 worker 由启动它的终端管理，可在该终端按 Ctrl+C 停止。

### Pigo Memory 可选扩展

在 `pigo-extensions` 仓库的 `pigo-memory/README.md` 查看从源码构建和独立安装的命令。用支持会话复盘的 Pigo 安装并启用 `pigo-memory@1.0.0`，然后照常启动终端或 RPC 会话。持久会话累计三个成功请求后可以自动触发一次复盘。可用 `--enable=false` 先安装，等准备好再启用。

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
