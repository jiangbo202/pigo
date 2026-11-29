# 开发与贡献

[项目首页](../README.md) · [技术文档](README.md)

欢迎提交问题和改进。报告问题时请附上 Pigo 版本、操作系统、终端、复现步骤及脱敏后的错误输出。安全问题请通过私下渠道报告。 [安全政策](SECURITY.md)

修改前先阅读对应设计文档、现有实现与测试。提交改动时说明解决的问题、用户可见行为和实际执行的验证。新增供应商或工具入口应复用已有模型、会话和权限逻辑。

终端界面基于 Bubble Tea，命令行基于 Cobra，终端 Markdown 渲染使用 Glamour。 [Bubble Tea](https://github.com/charmbracelet/bubbletea) · [Cobra](https://github.com/spf13/cobra) · [Glamour](https://github.com/charmbracelet/glamour)

在模块根目录执行以下检查，日常测试使用本地模拟服务和夹具。

```sh
go test ./...
go vet ./...
go test -race ./...
go build -o ./pigo ./cmd/pigo
./pigo --version
```

需要隔离配置和会话时，用临时目录设置 `PIGO_AGENT_DIR`。

[修复任务与真实模型冒烟](testing.md)
