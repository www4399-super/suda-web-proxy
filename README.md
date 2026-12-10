# 苏大 SD AI OpenAI 兼容代理

将苏州大学 SD AI 文本聊天里的 `deepseek-v4-flash`（`model_id=10`）接入支持 OpenAI 自定义服务的客户端。每位用户用自己的学号完成校方登录，并使用自己的苏大凭证。服务默认只监听本机。

## 功能与模型

| 接口 | 功能 |
| --- | --- |
| `GET /v1/models` | 列出 `deepseek-v4-flash`。列表由代理提供，校方在聊天请求时检查凭证。 |
| `POST /v1/chat/completions` | 文本对话。使用 `stream: true` 返回 SSE，省略该字段时一次性返回文本。 |

客户端提供的多轮文本历史会编码到一条上游输入中，每次请求生成新的 UUID。消息内容支持字符串和 OpenAI 文本片段数组。客户端采样参数由上游默认设置决定。支持 OpenAI 函数工具调用。文件上传、多模态、结构化输出、原生会话续接和令牌用量统计尚未实现。

## 获取凭证

1. 打开 [苏大 SD AI 文本对话](https://sdai.suda.edu.cn/chat?modelId=10)，用自己的学号在校方页面完成登录。
2. 打开浏览器开发者工具的「网络」面板，发送一条测试消息。在 `POST /backend/api/chat/start` 的请求头里找到 `Authorization`。
3. 在本机客户端的 API Key 栏填入 `Bearer ` 之后的值。凭证过期后，在校方网页重新登录并更新客户端配置。

代理按请求转发凭证，不保存学号、密码、验证码或凭证，也不执行校方登录和凭证续期。请勿把凭证写入源码、提交到 Git，或粘贴到工单和聊天里。

## 快速开始

需要 Go 1.20 或更新版本。在仓库根目录运行：

```sh
go run .
```

如果 8080 已被占用，可运行 `go run . -port 8081`，并同步修改客户端的 Base URL。上游请求默认最多运行 5 分钟，可用 `-upstream-timeout 90s` 调整。访问 `GET /healthz` 可检查进程是否在线。

在支持 OpenAI 自定义服务的客户端设置：

| 设置 | 值 |
| --- | --- |
| Base URL | `http://127.0.0.1:8080/v1` |
| API Key | 自己有效的苏大 Bearer 凭证，省略前缀 |
| 模型 | `deepseek-v4-flash` |

### 用 curl 验证

在 Bash 中输入凭证时不会回显。下面的命令将授权头从标准输入交给 curl。

```bash
read -r -s -p '苏大 Bearer 凭证: ' suda_key
printf '\n'
printf 'Authorization: Bearer %s\n' "$suda_key" |
  curl --no-buffer --header @- \
    --header 'Content-Type: application/json' \
    --data '{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"你好"}],"stream":true}' \
    http://127.0.0.1:8080/v1/chat/completions
unset suda_key
```

成功时会看到包含 `choices[].delta.content` 的 SSE 数据块，最后一帧是 `data: [DONE]`。将 `stream` 改为 `false` 可验证普通 JSON 响应。

## 接入 OpenCode

已用 OpenCode 1.18.29 联调真实上游，验证了流式文本、同一会话续聊，以及 `read → write → bash` 工具链。测试读取固定内容、核对写入文件与输入文件完全一致，并检查命令输出。[示例配置](opencode.example.json)使用 OpenCode 1.x 格式，包含文本代理 `suda-chat` 和工具代理 `suda-tools`。

在仓库目录启动代理：

```bash
go run . -port 8081
```

另开一个 Bash 终端，进入仓库目录后运行：

```bash
read -rs -p '苏大 Bearer 凭证（省略前缀）: ' suda_key
printf '\n'
OPENCODE_CONFIG="$PWD/opencode.example.json" SUDA_API_KEY="$suda_key" \
  opencode run --pure --agent suda-chat -m suda/deepseek-v4-flash '请只回复：接入成功'
unset suda_key
```

使用工具时，在你的项目目录启动 OpenCode。把下面的配置路径换成示例文件的绝对路径。示例允许读取项目文件，写入文件和运行命令时由 OpenCode 请求确认。

```bash
read -rs -p '苏大 Bearer 凭证（省略前缀）: ' suda_key
printf '\n'
OPENCODE_CONFIG="/路径/suda-web-proxy/opencode.example.json" SUDA_API_KEY="$suda_key" \
  opencode --pure --agent suda-tools -m suda/deepseek-v4-flash
unset suda_key
```

### 工具调用协议

苏大网页接口的联调响应只观察到了文本增量。代理把 OpenAI 工具定义和对话历史编码进上游请求，从完整回复中识别结构化调用，核对调用名和参数对象，再返回 OpenAI `tool_calls`。OpenCode 在本机执行，并在下一轮带上工具结果。读到的文件内容和命令输出可能随工具结果发给苏大上游。

带工具的请求会先缓冲上游回复，等解析完成再输出 SSE。工具调用依赖模型遵守输出格式，首包通常比纯文本流慢。自动模式下普通文本照常返回，必选工具模式下缺失或无效的调用会报错。

## 测试与排错

- `go test ./...` 默认运行离线测试，覆盖请求字段、鉴权、限流、流式和非流式转换、工具结果续接、无效工具拒绝，以及流意外中断。
- HTTP 401 或 403 表示凭证缺失或校方拒绝访问。请检查凭证是否过期，以及客户端是否重复添加了 `Bearer` 前缀。
- HTTP 429 表示上游限流，代理会转发上游提供的 `Retry-After`。HTTP 502 表示上游连接或响应异常，HTTP 504 表示上游请求超时。流开始后若发生错误，代理发送错误事件并关闭流。
- 已用有效凭证验证真实上游的流式与非流式返回，并用无效测试凭证验证 HTTP 401。

### 复测真实上游

联调测试会向校方发送两条简短消息，分别检查流式和非流式响应。两次请求均使用你的账号配额。凭证只在当前命令的环境中提供。

```bash
read -r -s -p '苏大 Bearer 凭证: ' suda_key
printf '\n'
SUDA_LIVE_TOKEN="$suda_key" go test -run '^TestLiveCompletion$' -count=1 -v
unset suda_key
```

## 项目结构

| 文件 | 内容 |
| --- | --- |
| `main.go` | HTTP 路由、上游请求及 SSE 转换 |
| `tools.go` | 工具定义、调用选择以及模型回复解析 |
| `main_test.go`、`tools_test.go` | 使用模拟上游验证转发和协议转换 |
| `live_test.go` | 可选的真实上游联调测试 |
| `go.mod` | Go 模块和最低版本 |

项目结构参考 [fanzha-ai-proxy](https://github.com/Ghostdehole/fanzha-ai-proxy) 和 [USTChat Cli](https://github.com/USTC-XeF2/ustchat)。工具适配参考 [llama.cpp 通用工具调用文档](https://github.com/ggml-org/llama.cpp/blob/master/docs/function-calling.md)。
