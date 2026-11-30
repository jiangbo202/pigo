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

## 开发和分发

- [开发第一个扩展](extensions/quickstart.md) 用 Python 编写工具、生成清单并本地安装。
- [子进程工具协议 v1](extensions/protocol-v1.md) 说明 JSONL 握手、工具调用、取消和输出限制。
- [发布扩展包](extensions/publishing.md) 说明如何打包到 GitHub Release，供用户按版本安装。
- [随包示例](../examples/essentials/package.json) 提供可直接安装的工具、Skill、模板和主题。

## Bash 审批示例

在 Pigo 源码目录安装 [示例包](../examples/bash-approval/package.json)，然后启动 Pigo。

```sh
pigo package install ./examples/bash-approval
pigo
```

模型请求的 Bash 命令匹配 `sudo` 或示例列出的递归删除写法时，终端会显示命令预览并等待确认。按 `y` 执行，按 `n` 或 `Enter` 拒绝。打印和 JSON 模式会拒绝需要确认的调用。规则对模型提交的命令文本做正则匹配，无法全面识别命令实际执行的操作。可以根据 [清单格式](extensions/protocol-v1.md#bash-审批清单) 修改规则。停用示例用 `pigo package disable bash-approval`。
