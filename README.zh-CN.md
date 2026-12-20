# acp-crew

[English](README.md) · [下载发行版](https://github.com/zedoCN/acp-crew/releases/latest) · [报告问题](https://github.com/zedoCN/acp-crew/issues)

让 Codex 等 MCP 宿主把工作交给 OpenCode 等外部代理。你可以同时发出两项审查，谁先完成就先读谁的结果，还能在原会话里继续追问。每个代理独占一个进程。整个桥接程序只有一个 Go 可执行文件，无需监听端口。

```text
                            ┌─ ACP → OpenCode · 模型 A · 评审代码
Codex ── MCP ── acp-crew ───┤
                            └─ ACP → OpenCode · 模型 B · 检查测试覆盖
```

宿主负责拆任务和验收，acp-crew 负责进程、会话和进度。模型、账号和工具由下游代理提供。两段通信都用标准输入输出。

## 快速开始

先安装并登录 [OpenCode](https://opencode.ai/docs/acp/)，确认它能在目标项目里正常工作。下载对应系统和架构的压缩包，把可执行文件放到 PATH。若已装 Go 1.25 或更新版本，也可以从源码安装，确保 Go 的 bin 目录在 PATH 中。

```sh
go install github.com/zedoCN/acp-crew@latest
acp-crew -version
```

在可信的项目目录里查询可选模型，再把服务注册给 Codex。查询会创建临时会话，不会发送任务。

```sh
acp-crew models -dir "$PWD"
codex mcp add crew -- acp-crew -dir "$PWD" -max-agents 2
```

这条注册命令会固定当前目录。即使从另一个项目打开 Codex，只要使用这份配置，代理仍会在原目录工作。如果只想在一个项目里使用，请使用宿主的项目级配置。移除注册可运行 `codex mcp remove crew`。

Windows 上若 PATH 只提供启动脚本，可以直接指定原生程序。在 PowerShell 中将下面的示例路径换成本机路径。

```powershell
acp-crew models -dir C:\src\demo -- C:\tools\opencode.exe acp
codex mcp add crew -- acp-crew -dir C:\src\demo -- C:\tools\opencode.exe acp
```

其他支持 stdio 的 MCP 宿主可以参考这份配置。桌面程序找不到命令时，请使用绝对路径。

```json
{
  "mcpServers": {
    "crew": {
      "command": "/path/to/acp-crew",
      "args": ["-dir", "/path/to/project", "-max-agents", "2"]
    }
  }
}
```

新开一次对话试试。

> 用 crew 同时启动两个只读助手。一个概括 README，另一个找出安装说明中缺失的步骤。谁先完成就向谁追问一个具体例子。收齐结果，总结分歧，最后关闭两个助手。

## 工具与示例

以下示例假设第二个代理先完成。实际调用时以返回的 ID 和轮次为准。若等待超时，继续等待即可。

```text
agent_spawn  {"name":"文档","prompt":"只读 README.md，列出安装步骤。"}
agent_spawn  {"name":"测试","prompt":"检查测试覆盖，找出两个缺口。"}
agent_wait   {"ids":["a1","a2"],"timeout_ms":10000}
agent_send   {"id":"a2","prompt":"哪个缺口更重要？给出文件名。"}
agent_wait   {"ids":["a1","a2"],"all":true}
agent_close  {"id":"a1","turn":1}
agent_close  {"id":"a2","turn":2}
```

| 工具 | 行为 |
| --- | --- |
| `agent_spawn` | 必填 `prompt`，可选 `name` 和 `model`。马上返回 ID。启动是否成功要看后续状态。 |
| `agent_list` | 查看当前轮次、状态、耗时、已知模型、工具次数和最近的工具名或类型，省略回答。 |
| `agent_wait` | `ids` 不能重复。默认任一结束就返回所有已结束的结果。设 `all: true` 等全部。`timeout_ms` 默认 15000，最大 60000，填 0 立即取快照。 |
| `agent_send` | 完成后用 `id` 和 `prompt` 续聊，沿用原会话，覆盖上一轮的回答。执行中拒绝插话。 |
| `agent_cancel` | 用 `id` 和当前 `turn` 取消运行中的任务并结束进程，暂时保留草稿。 |
| `agent_close` | 用 `id` 和当前 `turn` 关闭代理，释放名额并丢弃回答。仍在执行的工作会被取消。 |

- 等待超时会返回 `timed_out: true` 和所有目标的快照，草稿也在其中。后台继续工作。结果可以重复读取，所以等待下一个完成的任务时要移除已收取的 ID。
- 状态从 `starting`、`running` 走向 `completed`、`cancelled` 或 `failed`。取消期间可能短暂出现 `cancelling`。失败或取消后要关闭再新建。已完成的代理也占名额。
- 每轮最多保留 64 KiB 的 UTF-8 正文。留意 `truncated`、`denied_requests`、`error` 和 `stop_reason`。完成一轮对话后仍需验收实际产物。
- 所有代理共享目标目录。建议只允许一个代理写入主场景，其他代理分别输出到各自目录，或专门负责审查。需要独立工作区时，分别检出项目并注册不同的服务。

## 配置与边界

```text
acp-crew [serve|models] [-dir PATH] [-max-agents N] [-allow-once] [-- COMMAND ARGS...]
```

默认在当前目录使用 `opencode acp`，最多保留四个代理。启动命令和工作目录由操作者配置，调用工具时无法改写。传入 `model` 时请使用 `acp-crew models` 列出的完整 ID。若代理未提供模型选择器或未确认所选模型，本次任务会在发送提示词前失败。省略该字段使用默认模型。模型可用性和计费取决于下游服务。

会话状态保存在当前 MCP 连接的内存里。暂不支持断线续接、自动排队和执行中插话。下游代理可能独立保存历史。已在 macOS 和 Windows 上实测 OpenCode。其他 ACP 代理如果依赖客户端提供终端或文件操作，功能可能受限。

**进程独立，权限仍然共享。** 子进程继承运行账户、环境变量和本机访问能力。代理可能自行使用工具，无需向桥接程序申请。默认拒绝 ACP 权限请求。启用 `-allow-once` 后，每次请求只要提供 `allow_once` 就会被自动批准。取消无法撤销写入、扣费或外部操作。详见[安全说明](SECURITY.md)。

运行 `go test ./...` 即可在无模型密钥的环境验证。参见[贡献指南](CONTRIBUTING.md)和 [MIT 许可证](LICENSE)。
