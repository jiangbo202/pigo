# Pigo 扩展开发指南

一个扩展包可以提供工具、Skill、提示模板或主题。可执行工具通过 **子进程工具协议 v1** 接入，Go、Python 等语言都可使用。 [文档索引](README.md)

## 安装扩展

```sh
pigo package install ./examples/essentials
pigo package install github:jiangbo202/pigo-extensions/web-access@1.0.0
```

本地安装从包目录读取清单。GitHub 安装要求对应版本已发布为公开 Release，无需安装 Git 或 Go。安装后默认启用该版本，并授权其可执行工具。

用 `pigo package list` 查看状态。加 `--enable=false` 可先安装、稍后通过 `pigo package enable ID@VERSION` 启用。要停用扩展包，运行 `pigo package disable ID`。

## 开发和分发

- [开发第一个扩展](extensions/quickstart.md) 用 Python 编写工具、生成清单并本地安装。
- [子进程工具协议 v1](extensions/protocol-v1.md) 说明 JSONL 握手、工具调用、取消和输出限制。
- [发布扩展包](extensions/publishing.md) 说明如何打包到 GitHub Release，供用户按版本安装。
- [随包示例](../examples/essentials/package.json) 提供可直接安装的工具、Skill、模板和主题。
