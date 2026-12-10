# 苏大 SD AI OpenAI 兼容反代

将苏州大学 SD AI 的 `deepseek-v4-flash`（网页模型 ID 10）接入兼容 OpenAI 的 Agent 和 SDK。支持 Chat Completions 和 Responses 的文本、流式输出、多轮对话与函数工具调用。代理监听本机，校方登录在苏大网页完成。

## 下载和启动桌面端

从 [v1.0.0 Release](https://github.com/www4399-super/suda-web-proxy/releases/tag/v1.0.0) 下载并解压对应的桌面包。仓库和 Release 为私有，需要登录有访问权限的 GitHub 账号。

| 系统 | 桌面包 | 独立命令行反代 |
| --- | --- | --- |
| Windows x64 | [桌面版 ZIP](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-desktop-v1.0.0-windows-amd64.zip) | [命令行版 ZIP](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-proxy-v1.0.0-windows-amd64.zip) |
| macOS Apple 芯片 | [桌面版 ZIP](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-desktop-v1.0.0-darwin-arm64.zip) | [命令行版 ZIP](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-proxy-v1.0.0-darwin-arm64.zip) |
| macOS Intel | [桌面版 ZIP](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-desktop-v1.0.0-darwin-amd64.zip) | [命令行版 ZIP](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-proxy-v1.0.0-darwin-amd64.zip) |
| Linux x64 | [桌面版 tar.gz](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-desktop-v1.0.0-linux-amd64.tar.gz) | [命令行版 tar.gz](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-proxy-v1.0.0-linux-amd64.tar.gz) |

打开解压后的 Windows `suda-desktop.exe`、macOS `SUDA SD AI Proxy.app` 或 Linux `suda-desktop`。应用会尝试启动本机反代。首次启动若 8080 被占用，应用会尝试 8081。也可在窗口中改端口后启动。窗口可复制 Base URL、模型名、Agent API Key 和管理密钥，也可打开本机授权页。

桌面端直接运行 Go 反代，Agent 连接的是窗口中显示的本机地址。首次导入苏大凭证可使用下面的浏览器扩展，也可在授权页手动导入。

## 命令行启动

可以直接解压 Release 的独立程序，在它所在的目录执行 `./suda-proxy -managed-state .suda/auth.json`。Windows PowerShell 使用 `.\suda-proxy.exe -managed-state .suda/auth.json`。从源码运行时，需要满足 `go.mod` 声明的 Go 版本：



```bash
go run . -managed-state .suda/auth.json
```

在仓库根目录另开一个终端，查看本机生成的两把密钥：

```bash
go run . -managed-state .suda/auth.json -show-keys
```

1. 打开 [本机授权页](http://127.0.0.1:8080/auth)，点击「在苏大重新授权」。首次使用时在苏大页面用自己的学号登录。
2. 在苏大聊天页的浏览器开发者工具里打开「网络」，发送一条测试消息。找到 `POST /backend/api/chat/start`，从请求头的 `Authorization` 取出 `Bearer ` 后的值。
3. 将新凭证和终端里的 **Management Key** 填入本机授权页。校方验证成功后，本机代理完成绑定。
4. 在 Agent 中填写以下配置。

| 设置 | 值 |
| --- | --- |
| Base URL | `http://127.0.0.1:8080/v1` |
| API Key | 终端里的 **Agent API Key** |
| 模型 | `deepseek-v4-flash` |
| 协议 | Chat Completions 或 Responses |

苏大凭证和本机密钥都保存在本机状态文件中。Linux 和 macOS 使用 `0600` 权限，Windows 桌面版使用当前用户的本地应用数据目录。每个托管状态文件绑定一个苏大账号，一个运行实例使用一个状态文件。需要另一个账号时，用单独的 `-managed-state` 路径和端口。默认端口为 8080，可使用 `-port 8081`，并同步调整客户端地址。上游请求超时可用 `-upstream-timeout 90s` 调整。

使用 `go run .` 可以沿用 Bearer 透传模式，API Key 直接填写调用者自己的苏大凭证。各调用者的 Responses 历史按请求密钥隔离。

## 重新授权

托管模式下，收到 `401` 和 `suda_reauth_required` 时，回到本机授权页重新授权并导入新凭证，Agent 继续使用原 API Key。浏览器还有苏大有效登录会话时，校方页面可能直接回跳。是否需要重新输入学号由苏大登录状态决定。

### 安装 Chrome 或 Edge 扩展

1. 下载并解压 [浏览器扩展 ZIP](https://github.com/www4399-super/suda-web-proxy/releases/download/v1.0.0/suda-browser-extension-v1.0.0.zip)。
2. 在 Chrome 打开 `chrome://extensions`，或在 Edge 打开 `edge://extensions`。开启「开发者模式」，选择「加载已解压的扩展程序」，选中解压后**直接包含 `manifest.json`** 的文件夹。
3. 打开扩展，填入本机代理地址，例如 `http://127.0.0.1:8080`，地址末尾不用加 `/v1`。从桌面端「复制管理密钥」，或使用命令行输出的 **Management Key**。粘贴到扩展后点击「配对」。
4. 需要换发凭证时点击「重新授权」。校方回跳后，扩展会自动导入新凭证。扩展显示更新成功后，Agent 仍可使用原 Key。

### 真实续期验证

在独立 Chromium 中完成首次苏大登录后，点击扩展「重新授权」。校方直接回跳，未再次要求输入学号。扩展自动导入换发凭证，代理确认仍为同一苏大账号。使用续期前同一把本地 API Key 发起 Chat Completions，收到了真实模型回复。该次真实浏览器验证使用 Chromium，未单独在 Chrome 或 Edge 重跑。

更换凭证前，代理通过苏大的账号信息接口验证凭证并校对已绑定账号。更换失败时保留原凭证。如果某个聊天请求遭遇 401，同时另一个请求已完成凭证更新，代理在发送任何聊天内容前最多重试一次。代理新增的本机请求使用授权头或 POST 请求体传递凭证。

## 支持的接口

| 接口 | 支持内容 |
| --- | --- |
| `GET /healthz` | 本机进程存活，不消耗模型配额 |
| `GET /v1/models` | 列出 `deepseek-v4-flash` |
| `GET /v1/models/{id}` | 返回已知模型详情 |
| `POST /v1/chat/completions` | 文本、消息历史、SSE、函数调用和工具结果 |
| `POST /v1/responses` | 文本、自定义函数、SSE、`previous_response_id` 短期续聊 |
| `GET /auth` | 仅托管模式启用的本机授权页 |

- **Chat Completions** 接收 `model`、`messages`、`stream`、`tools`、`tool_choice`、`parallel_tool_calls`。消息支持字符串和文本片段数组。多轮对话由客户端发送完整的历史。默认生成一条回复。
- **Responses** 接收 `model`、`input`、`instructions`、`stream`、`tools`、`tool_choice`、`parallel_tool_calls`、`previous_response_id`、`store`。输入可为文本，或由文本消息、`function_call` 和 `function_call_output` 构成的数组。顶层 `instructions` 只用于当次请求。默认保留短期历史，单条最多 1 MiB，整个进程最多 64 条，有效期 30 分钟；重启会清空。可用 `store: false`，由客户端携带完整历史。
- **工具调用** 由 Agent 执行。代理基于苏大文本输出生成 OpenAI 结构化调用，严格工具的参数会经过本地 JSON Schema 校验。带工具的上游回复会缓冲后再解析，即使客户端开启 SSE，首包也可能较慢。读到的文件内容及命令输出可能作为工具结果发送到苏大。
- **能力范围** 目前提供纯文本和自定义函数。可靠的 token 用量未知，返回 `null` 或省略计数。采样参数和输出长度由上游决定。图像、音频、嵌入、服务器内置工具、后台任务和结构化文本输出暂不支持。

### 长对话与上下文大小

苏大聊天接口会存储发送的文本，内容过长时可能返回数据库错误 1406。代理以真实联调成功的 **48 KiB** 作为发送预算。超过预算时，代理会缩短工具说明并按完整轮次淘汰较早的历史。当前用户问题、系统指令和相互关联的工具调用会保留；必要时，大段工具输出会保留头尾并标记省略。最小内容仍然过长时，返回 `context_length_exceeded`。

桌面端的 **Last request context** 会显示最近一次请求的压缩前后大小。调试时给 curl 加 `-i`，可以看响应头：

| 头部 | 含义 |
| --- | --- |
| `X-SUDA-Context-Original-Bytes` | 压缩前的合并内容，单位为 UTF-8 字节 |
| `X-SUDA-Context-Bytes` | 实际交给苏大的内容字节数 |
| `X-SUDA-Context-Budget` | 本代理的字节预算 |
| `X-SUDA-Context-Trimmed` | 本次请求经过缩减时为 `true` |

这些数字按合并后的内容计算，包括工具定义，适合排查存储长度限制。OpenCode 的会话累计用量与单次请求长度是不同的指标。需要保留长期任务的目标和进度时，也可以先用 OpenCode 的 `/compact` 生成摘要，再继续对话。

### curl

在 Bash 中输入 Agent API Key。透传模式则输入自己的苏大 Bearer 凭证。

```bash
read -rs -p 'API Key: ' suda_key
printf '\n'
printf 'Authorization: Bearer %s\n' "$suda_key" |
  curl -sS --fail-with-body --no-buffer --header @- \
    --header 'Content-Type: application/json' \
    --data '{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"你好"}],"stream":true}' \
    http://127.0.0.1:8080/v1/chat/completions
unset suda_key
```

Chat Completions 流式响应以 `data: [DONE]` 结束。Responses 则使用 `response.output_text.delta`、`response.completed` 等带类型的事件。

### 通用 Agent

在 Agent 的自定义模型设置中选择 **OpenAI 兼容**，Base URL 填桌面端显示的 `http://127.0.0.1:8080/v1`，API Key 填桌面端复制的 **Agent API Key**，模型填 `deepseek-v4-flash`。若客户端要求指定 API 类型，优先选 Chat Completions，也可选 Responses。管理密钥只用于凭证导入和扩展配对。

### OpenAI Python SDK

安装 `openai`，在当前 shell 设置 `SUDA_API_KEY`，然后运行：

```python
import os
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:8080/v1", api_key=os.environ["SUDA_API_KEY"])
result = client.responses.create(model="deepseek-v4-flash", input="你好", store=False)
print(result.output_text)
```

### OpenCode

[示例配置](opencode.example.json)使用 OpenCode 1.x 的自定义 Provider。选择 `suda-tools` 可以读写文件和执行命令，写入和命令默认由 OpenCode 请求确认。选择 `suda-chat` 可只用文本聊天。

```bash
read -rs -p 'API Key: ' suda_key
printf '\n'
OPENCODE_CONFIG="$PWD/opencode.example.json" SUDA_API_KEY="$suda_key" \
  opencode --pure --agent suda-tools -m suda/deepseek-v4-flash
unset suda_key
```

## 测试与排错

```bash
go test -race ./...
go vet ./...
node --test browser-extension/background.test.cjs
```

- `401 suda_reauth_required` 表示托管账号需要重新授权。普通 401 也可能是客户端填错本机 API Key。
- `409 suda_account_mismatch` 表示导入的凭证属于另一个苏大账号。
- `429` 表示苏大限流，代理转发存在的 `Retry-After`。 `502` 表示上游连接或响应异常，`504` 表示上游超时。
- `response_not_found` 表示历史过期、不属于当前凭证、未保存或已被清理。用完整历史重新发起请求。
- 可选真实上游测试使用调用者自己的苏大凭证。值只需传给当前测试进程，测试会发送两条短消息。

```bash
read -rs -p '苏大 Bearer 凭证: ' suda_key
printf '\n'
SUDA_LIVE_TOKEN="$suda_key" go test -run '^TestLiveCompletion$' -count=1 -v
unset suda_key
```

## 项目结构

| 模块 | 职责 |
| --- | --- |
| `main.go`、`config.go`、`routes.go` | CLI 启动、配置和 HTTP 路由 |
| `main_desktop.go`、`desktop-assets/` | Go／Fyne 桌面端和界面字体 |
| `auth.go`、`templates/`、`browser-extension/` | 本机授权、凭证替换和浏览器回跳 |
| `upstream.go` | 校方账号验证、聊天请求和 SSE 读取 |
| `adapter.go`、`tools.go` | 对话输入、工具选择和结构化工具调用 |
| `chat.go`、`responses.go`、`response_store.go` | 两套 API 的响应序列化、SSE 和短期历史 |
| `*_test.go`、`.github/workflows/`、`scripts/` | 回归测试、GitHub CI 和发布打包 |

项目结构参考 [fanzha-ai-proxy](https://github.com/Ghostdehole/fanzha-ai-proxy) 与 [USTChat Cli](https://github.com/USTC-XeF2/ustchat)，工具协议适配参考 [llama.cpp 通用工具调用](https://github.com/ggml-org/llama.cpp/blob/master/docs/function-calling.md)。
