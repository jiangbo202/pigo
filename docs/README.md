# Pigo 文档

## 安装和使用

- [安装 Pigo](install.md) 从 GitHub Releases 下载安装包、校验文件，或使用 Go 安装。 [English](install.en.md)
- [日常使用](usage.md) 查阅常用命令、会话操作和脚本调用。
- [会话导入、导出和用量](usage.md#会话导入导出和用量) 导入 Pi 会话、导出 HTML 或 JSONL，查看 token 和费用。
- [权限档位](usage.md#权限档位) 选择逐次审批、只读或 Linux 隔离模式。
- [审查和撤销改动](usage.md#审查和撤销改动) 查看内置文件工具的修改记录与 diff，恢复选中的文件。
- [本地诊断](usage.md#本地诊断) 检查模型、配置、会话目录和扩展，导出脱敏报告。
- [Go SDK](sdk.md) 在 Go 程序里接入 Pigo，观察运行、补充指令和排队跟进。
- [RPC 断线重连](message-system/events.md#rpc-断线重连) 查看运行快照字段及事件接续方式。
- [安装与开发扩展](extensions.md) 安装扩展包、实现工具协议和发布版本。

## 开发与维护

- [架构与任务时序](architecture.md) 查看运行时模块如何协作和执行一次任务。
- [消息系统实现指南](message-system.md) 阅读上下文、工具结果、事件驱动及会话树的实现，并对照 Pi。
- [开发与贡献](development.md) 构建、测试和报告问题。
- [回归测试与模型冒烟](testing.md) 运行兼容性回归、性能基准和真实模型检查。

[项目首页](../README.md) · [English README](README.en.md) · [变更记录](CHANGELOG.md) · [安全政策](SECURITY.md) · [第三方许可与来源](THIRD_PARTY_NOTICES.md)
