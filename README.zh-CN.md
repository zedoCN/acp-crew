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
| `agent_close` | 用 `id` 和当前 `turn` 关闭代理，释放名额并丢弃回答。仍在执行的工作会被取消。`closed: true` 确认名额已释放，`state` 记录末轮结果。 |

- 等待超时会返回 `timed_out: true` 和所有目标的快照，草稿也在其中。后台继续工作。结果可以重复读取，所以等待下一个完成的任务时要移除已收取的 ID。
- 状态从 `starting`、`running` 走向 `completed`、`cancelled` 或 `failed`。取消期间可能短暂出现 `cancelling`。失败或取消后要关闭再新建。已完成的代理也占名额。
- 每轮最多保留 64 KiB 的 UTF-8 正文。留意 `truncated`、`denied_requests`、`error` 和 `stop_reason`。完成一轮对话后仍需验收实际产物。
- 所有代理共享目标目录。建议只允许一个代理写入主场景，其他代理分别输出到各自目录，或专门负责审查。需要独立工作区时，分别检出项目并注册不同的服务。

## 按需开启功能

将[配置示例](config.example.json)复制到项目目录外的可信位置，替换成这台机器上的路径或地址，移除不用的服务。通过 `-config` 指向文件，修改后重新连接 MCP。

```sh
codex mcp add crew -- acp-crew -config /absolute/path/to/crew.json
```

`{"features":[]}` 只保留基础六个工具。`{"features":["discovery","images"]}` 额外开放能力发现和图片参数。省略 `features` 表示启用全部可选功能。未开放的字段会从调用参数中移除。只有发现和历史会额外增加工具。

| 配置项 | 用法 |
| --- | --- |
| `discovery` | `agent_discover {}` 列出模型、模式、推理档位、可用能力和 MCP 名称。可指定 `model` 检查该模型。会创建无提示词的临时会话，部分后端会保留空会话或记住模型选择。 |
| `images` | 在 `agent_spawn` 或 `agent_send` 传 `images` 相对路径数组。限项目目录内 PNG、JPEG、WebP，最多四张，合计不超过 6 MiB。图片会发给后端，协议支持传图不代表每个模型都能看图。 |
| `history` | `agent_history` 列出当前目录的后端会话，包括其他客户端创建的会话。传 `cursor` 继续读取 `next_cursor` 指向的下一页。通过 `resume_session` 恢复对话。 |
| `fork` | 用 `fork_session` 传入来源会话 ID，得到独立分支。使用实验性的 ACP `session/fork`。 |
| `mode`、`effort` | 在创建代理时指定工作模式和推理强度。以实际发现结果为准。任何指定项未被确认时，不会下发任务。`mode_status` 和 `effort_status` 分别显示可用（`available`）、配置禁用（`disabled`）或后端未声明（`not_advertised`）。 |
| `mcp` | 在 `mcp_servers` 中配置 stdio 程序绝对路径和参数数组，或 Streamable HTTP 地址。代理按名称选择。没有配置服务时隐藏该参数。 |

以下示例的模型、档位和工具名需替换为实际值。

```text
agent_discover {}
agent_spawn    {"model":"provider/model","mode":"plan","effort":"low","images":["design.png"],"mcp_servers":["docs"],"prompt":"结合文档检查设计稿。"}
agent_wait     {"ids":["a1"]}
agent_close    {"id":"a1","turn":1}
agent_history  {}
agent_spawn    {"fork_session":"<session_id>","prompt":"换一种方案试试。"}
agent_spawn    {"resume_session":"<session_id>","prompt":"继续原来的审查。"}
```

先从等待结果中记录后端 `session_id`，关闭原代理后再恢复或分支。分支创建并取得新 ID 后，才可再次使用来源会话。收齐回答后关闭各个代理。恢复和分支都依赖后端在 `session/list` 中返回目录匹配的记录，最多检查 100 页。历史标题应视作外部数据。

恢复和分支时要重新选 MCP。默认不附加任何服务。`requested_mcp_servers` 仅记录发送的请求，是否成功连接应以实际工具结果为准。后端本身的工具和全局配置仍然生效，分配工具无法保证权限隔离。

## 配置与边界

```text
acp-crew [serve|models] [-config FILE] [-dir PATH] [-max-agents N] [-allow-once] [-- COMMAND ARGS...]
```

默认在当前目录使用 `opencode acp`，最多保留四个代理。启动命令和工作目录由操作者配置，调用工具时无法改写。传入 `model` 时请使用 `acp-crew models` 列出的完整 ID。若代理未提供模型选择器或未确认所选模型，本次任务会在发送提示词前失败。省略该字段使用默认模型。模型可用性和计费取决于下游服务。

实时任务保存在当前 MCP 连接的内存里。恢复已保存的历史可以接续上下文，无法恢复正在运行的进程。暂不支持自动排队和执行中插话。已在 macOS 和 Windows 上实测 OpenCode。其他 ACP 代理如果依赖客户端提供终端或文件操作，功能可能受限。

**进程独立，权限仍然共享。** 子进程继承运行账户、环境变量和本机访问能力。代理可能自行使用工具，无需向桥接程序申请。默认拒绝 ACP 权限请求。启用 `-allow-once` 后，每次请求只要提供 `allow_once` 就会被自动批准。取消无法撤销写入、扣费或外部操作。详见[安全说明](SECURITY.md)。

运行 `go test ./...` 即可在无模型密钥的环境验证。参见[贡献指南](CONTRIBUTING.md)和 [MIT 许可证](LICENSE)。
