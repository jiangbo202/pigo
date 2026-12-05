# 第三方许可声明

Pigo 贡献者拥有版权的代码、文档、示例和测试材料适用 [MIT 许可](../LICENSE)。第三方内容保留其原有版权与许可声明。

## Go Gopher

README 页首的 `docs/assets/pigo-gopher.png` 改编自 Renée French 设计的 Go Gopher，加入了 Pigo 的终端面板和提示符。该插图按 CC BY 4.0 提供。 [Go Gopher 原作说明](https://go.dev/blog/gopher) · [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)

## Pi

- 项目 [Pi](https://github.com/earendil-works/pi)
- 参考提交 [`ee51e4a72498c335ec153b8215939543508697c9`](https://github.com/earendil-works/pi/tree/ee51e4a72498c335ec153b8215939543508697c9)
- 上游许可 [MIT License](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/LICENSE)
- 上游版权 `Copyright (c) 2026 Earendil Inc.`

### 参考范围与来源记录

Pigo 参考了 Pi 的终端交互习惯，以及模型、Agent、会话和工具的职责划分。下列文件与目录记录了主要的设计和行为参考。

| Pigo | Pi 固定版本的参考入口 |
| --- | --- |
| Agent 循环 `internal/agent/agent.go`、模型与供应商 `internal/model/` | [Agent 循环](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/agent/src/agent-loop.ts)、[模型类型](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/ai/src/types.ts) |
| 工具 `internal/tools/`、会话 `internal/session/` | [内置工具](https://github.com/earendil-works/pi/tree/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/tools)、[会话管理](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/session-manager.ts)、[压缩](https://github.com/earendil-works/pi/tree/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/compaction) |
| 终端交互 `internal/cli/`、配置 `internal/config/`、资源 `internal/resources/` | [交互模式](https://github.com/earendil-works/pi/tree/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/modes/interactive)、[设置管理](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/settings-manager.ts)、[资源加载](https://github.com/earendil-works/pi/blob/ee51e4a72498c335ec153b8215939543508697c9/packages/coding-agent/src/core/resource-loader.ts) |

2026-11-29 核对了首发源码快照中的代码、提示词、文档、示例和夹具。对照固定版本中 Git 跟踪的文件，进行了整文件与连续文本比对，并人工复核了命中及系统提示、Agent 循环、会话与工具等重点实现。发现的连续文本重合集中在会话导出的通用 HTML 页头。按本次可用材料，未确认需要逐文件声明的 Pi 实质复制或改编。文本比对对跨语言移植和改写的覆盖有限，当前快照也缺少更早的开发历史可供追溯。

如确认有实质复制或改编，在相关文件或配套说明中记录上游路径、提交和修改内容，并在此补充文件对应关系。保留上游版权和许可声明。

### Pi 的完整 MIT 许可

以下文本保留参考版本的版权与许可声明。

```text
MIT License

Copyright (c) 2026 Earendil Inc.

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## 协议与测试材料

- `internal/model/chatgpt/` 中的注册与推理请求字段按公开协议核对。 [OpenAI 登录文档](https://developers.openai.com/siwc/token-sharing-open-source/sign-in) · [OpenAI 模型与推理文档](https://developers.openai.com/siwc/token-sharing-open-source/models-and-inference)
- `testdata/compat/v0.2.0-beta.1/` 中的兼容性夹具来自 Pigo 自身候选版在本地模拟模型和内置示例扩展下的运行记录。`testdata/repair/` 用于离线测试，包含简单的 Go 示例和重复生成的文本样本。

## Go 运行时与依赖

源码依赖及版本见源码仓库的 `go.mod` 和 `go.sum`，各依赖适用其自身许可。

使用项目发布工具构建归档时，会收集 Go 运行时及目标平台实际使用的 Go 模块许可证，并生成以下文件。

| 发布包路径 | 内容 |
| --- | --- |
| `LICENSE` | Pigo 自有内容的 MIT 许可 |
| `docs/THIRD_PARTY_NOTICES.md` | 本声明，包含 Pi 的来源及完整许可 |
| `THIRD-PARTY.md` | 当前构建的 Go 运行时和依赖许可索引 |
| `licenses/` | Go 运行时及依赖的许可原文，以及检出的 `NOTICE`、`PATENTS` 等声明 |

分发源码或二进制时，应保留适用的第三方许可及版权声明。新增非 Go 依赖或资源时，应补充来源、版本和许可，并确认对应声明纳入发布包。
