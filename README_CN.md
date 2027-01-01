<div align="center">

<a href="https://langbot.app">
<img src="https://raw.githubusercontent.com/langbot-app/LangBot/master/res/logo-blue.png" width="96" alt="LangBot"/>
</a>

<h1>LangBot CLI</h1>

<p>从终端管理 LangBot Workspace 与自部署实例。</p>

[English](README.md) / 简体中文 / [繁體中文](README_TW.md) / [日本語](README_JP.md) / [Español](README_ES.md) / [Français](README_FR.md) / [한국어](README_KO.md) / [Русский](README_RU.md) / [Tiếng Việt](README_VI.md)

[![Release](https://img.shields.io/github/v/release/langbot-app/langbot-cli)](https://github.com/langbot-app/langbot-cli/releases/latest)
[![CLI checks](https://img.shields.io/github/actions/workflow/status/langbot-app/langbot-cli/ci.yml?branch=main&label=checks)](https://github.com/langbot-app/langbot-cli/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/github/license/langbot-app/langbot-cli)](LICENSE)

<a href="https://langbot.app">官网</a> ｜
<a href="https://github.com/langbot-app/LangBot">LangBot 主库</a> ｜
<a href="https://github.com/langbot-app/langbot-cli/releases">版本发布</a> ｜
<a href="https://github.com/langbot-app/langbot-cli/issues">问题反馈</a>

</div>

<p align="center">
<a href="#installation">安装</a> ·
<a href="#connection">连接实例</a> ·
<a href="#deployment">本机部署</a> ·
<a href="#resources">资源管理</a> ·
<a href="#automation">自动化</a> ·
<a href="#source">源码构建</a>
</p>

---

LangBot 的独立命令行工具，二进制名为 `lbctl`。它通过 HTTP 管理 Workspace 资源，支持多 context、身份与能力发现、资源管理、RAG 配置发现、聊天 扩展与试运行、运行记录和 Sandbox 诊断、异步任务等待，以及原生 Python 和 Docker Compose 部署的安装、接管、启停和升级。

当前源码需配套包含以下能力的 LangBot Core：

- API Key 鉴权的 `/api/v1/system/context` 与 `/api/v1/system/capabilities`。
- Bot、聊天、Knowledge Base、Provider、Model、Plugin、Skill、MCP Server 与任务查询接口。
- Provider/Model 查询的服务端脱敏参数 `include_secret=false`。

`lbctl` 根据 Core 声明的 capability、Workspace 绑定和权限执行操作。

<a id="installation"></a>

## 安装

macOS、Linux 或 Windows Git Bash：

```sh
curl -fsSL https://download.langbot.app/install.sh | sh
```

Windows PowerShell：

```powershell
irm https://download.langbot.app/install.ps1 | iex
```

安装脚本会自动选择当前平台的二进制并校验 SHA-256。Shell 脚本默认安装到 `~/.local/bin`；PowerShell 脚本默认安装到 `%LOCALAPPDATA%\Programs\lbctl` 并加入用户 `PATH`。

下载域名由 Cloudflare Workers 分发，安装脚本、二进制和校验文件均从镜像获取。发行包同步自 [GitHub Releases](https://github.com/langbot-app/langbot-cli/releases)，也可以在那里直接下载原始文件。设置 `LBCTL_VERSION` 可安装指定的已发布版本。

<a id="source"></a>

## 源码构建

```sh
make build
./bin/lbctl version
./bin/lbctl --help
```

Go 基线为 1.26。编译后的二进制可直接运行；本机部署管理支持原生 Python 和 Docker Compose。

<a id="connection"></a>

## 配置远端实例

API Key 由环境变量或单次 stdin 提供。配置路径按 `--config` → `LANGBOT_CONFIG` → `~/.config/langbot/config.yaml` 选择，只保存环境变量名，不保存 Key 明文。`context list`、`context show`、`status` 和 `doctor` 会显示当前配置路径；`context show` 不带名称时查看当前环境。离线显示“凭据可用”仅说明变量已设置，实际鉴权用 `context check` 或 `whoami` 验证。

先在目标 LangBot 管理页面完成初始化，再通过 API Key 管理创建 Workspace API Key。需要鉴权的命令会检测缺失凭据，提示实际使用的环境变量、隐藏输入的 PowerShell/Bash 设置示例，以及保留原连接选项运行 `whoami` 的验证步骤。JSON/YAML 提供 `error.reason` 和 `error.guidance`；错误类型仍为 `auth`，退出码为 3。服务端拒绝已有 Key 与环境变量未设置会分别提示；CLI 不自动等待输入，也不保存 Key。

先查询 Key 对应的 Workspace：

```sh
export LANGBOT_PRODUCTION_API_KEY='<api-key>'

LANGBOT_API_KEY="$LANGBOT_PRODUCTION_API_KEY" \
  lbctl --endpoint https://bot.example.com/langbot whoami
```

保存一次目标即可。首次写入时会按 Key 自动选定 Workspace 并记住：

```sh
lbctl context add production \
  --endpoint https://bot.example.com/langbot \
  --api-key-env LANGBOT_PRODUCTION_API_KEY \
  --timeout 15s

lbctl context use production
lbctl context check production
lbctl whoami
lbctl capabilities
```

管理多个目标：

```sh
lbctl context add dev --endpoint http://localhost:5300 \
  --api-key-env LANGBOT_DEV_API_KEY
lbctl context list
lbctl context show production
lbctl context check --all
lbctl --context dev whoami
lbctl context update production --timeout 30s
lbctl context remove dev --yes
```

连接参数按以下优先级解析，并校验所选目标与凭据。

| 参数 | 优先级 |
|---|---|
| Context | `--context` → `LANGBOT_CONTEXT` → 当前 context |
| Endpoint | `--endpoint` → `LANGBOT_ENDPOINT` → context 配置 |
| Key | `--api-key-stdin` → `LANGBOT_API_KEY` → context 的环境变量引用 |
| 超时 | `--timeout` → `LANGBOT_TIMEOUT` → context 配置 → 30s |

`--api-key-stdin` 用于单次调用，不能与 `--file -` 同时使用。`--endpoint` 搭配 `LANGBOT_API_KEY` 或 `--api-key-stdin` 也可直接读写，适合单次调用；为其他 URL 保存的 Key 不会被复用。未选择目标时，lbctl 使用唯一的已保存 context 或唯一已安装的本机实例。之后若该 context 换成了其他 Workspace 的 Key，命令会以 `target_mismatch` 停止。

提供 Key 后应关闭 stdin 输入流。凭据输入等待使用解析后的 `--timeout` / `LANGBOT_TIMEOUT` / context 超时（默认 30s），与单次 HTTP 请求分别计时；超时返回 `network`、`reason: stdin_timeout` 和退出码 7，不发送鉴权请求。

## 在本机运行 Coding Agent

新建 Coding Agent 推荐使用 lbctl Runtime。`CodexAgent`、`ClaudeCodeAgent` 和 `ACPAgentRunner` 通过插件 SDK 调用本地编程工具的方式**已弃用**，后续不再新增功能。已有插件绑定及 SSH、Daemon 配置可以继续使用，无需配对。接入 Runtime 会保留原有绑定。如需并行试用，可另建一个 Agent，选择已接入执行机上的程序。

### 接入执行机

在工作区的「运行时」页面复制接入命令。已安装 lbctl 时，在准备运行程序的机器上执行以下命令。

```sh
lbctl setup --endpoint https://core.example
```

首次安装时，可用以下脚本下载并校验 lbctl，然后直接进入配对流程。请使用包含 setup 命令的发行版和配套 Core。

```sh
curl -fsSL https://raw.githubusercontent.com/langbot-app/langbot-cli/main/install.sh | sh -s -- --setup --endpoint https://core.example
```

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/langbot-app/langbot-cli/main/install.ps1))) --setup --endpoint https://core.example
```

登录后核对短码，连接电脑。SSH 环境可加 `--no-browser`，在自己的另一台设备打开终端中的链接。执行机只需主动连接 Core。

CLI 会自动发现支持的程序，包括连接后新装的程序。Linux 和 macOS 上有 Node.js 22+ 和 npm 时，CLI 会在用户私有目录准备缺少的 Codex 和 Claude Code 适配器。Windows 需要原生 ACP 可执行程序。程序以当前系统用户身份运行。执行 `lbctl runtime revoke codex --profile default --yes` 后，自动发现会跳过 Codex，直到手动恢复授权。

默认尝试通过用户级 systemd、launchd 或 Windows 任务计划程序设置登录自启。服务管理器不可用时请保持前台进程运行。添加 `--foreground` 可跳过自动注册，用 `--name` 修改首次接入时的显示名称，用 `--profile` 区分多个本地连接。用 `lbctl runtime paired` 查看当前配置。退出时先在 Core 撤销执行机，再运行 `lbctl runtime unpair --yes` 移除本机自启服务和凭据。如果使用了命名配置，请指定相同的 `--profile`。

Agent 配置会自动显示程序为新会话选用的模型和思考强度，未返回的项目显示「无法读取」。刷新会保留手动选择，点击「取消指定」可恢复使用程序的设置。每个配对配置都有独立的 `LANGBOT_HOME/paired/<profile>/runtime-home`。在该目录的 `.codex/config.toml` 里配置 `[model_providers.<id>]` 便可选择 Codex 服务商。OpenCode 从模型列表中识别服务商。模型凭据留在执行机。

### 本机一体化部署（All-in-One）

Core 和 Coding Agent 在同一台机器上时，用 `lbctl install --driver native` 安装的实例会自动托管名为 `local` 的 Runtime。安装对应的 ACP 程序即可，无需安装 LangBot Runner 插件。使用支持此功能的 Core 和 lbctl，切换到实例所属的系统账户，依次执行以下命令。

```sh
lbctl runtime local -o json
lbctl runtime trust opencode
lbctl runtime trust opencode --yes
```

第一条命令只在当前 PATH 中查找支持的程序，不会启动它们。使用 Antigravity 时，请安装支持 `agy acp` 的 `agy`，程序 ID 为 `antigravity`。核对第二条命令显示的程序路径和参数后，用第三条命令批准。实例记录解析后的程序路径和启动规格摘要，WebUI 可查看已检测到的程序，只有已授权且仍可用的程序允许执行。在 Agent 或聊天流水线中选择 `runtime:local/opencode`。有多个实例时可用 `--name` 或 `--dir` 指定目标。

托管进程使用实例已有的本地 API Key 连接本机回环端口，随 Core 启停。无需单独启动守护进程或手动输入密钥。Agent 使用服务账户运行，独立的主目录为实例目录下的 `runtime-home`。需要时在此配置模型服务。请保护好该账户和目录。LangBot 只向子进程传递短期运行凭证。

用 `lbctl runtime revoke opencode --yes` 撤销授权。改变授权集合会重连本地节点并中断其运行中的任务，请先等待任务结束。升级 CLI 后，已运行的实例可能需要重启一次以加载新功能。签名清单和自定义规格请按下文显式配置。

### 在 WebUI 中配对另一台机器

在工作区的「运行时」页面添加执行机，复制一次性命令。在目标机器安装兼容的 lbctl，核对 Core 的 HTTPS 地址后，用机主账号执行。配对码在使用或过期前需保密。

```sh
lbctl runtime pair --endpoint https://core.example --code ONE_TIME_CODE
```

lbctl 只查找 PATH 中的程序，不会启动它们。核对本机路径和参数后输入要批准的程序 ID，多个 ID 用英文逗号分隔。直接回车可仅配对，尚未安装或批准任何程序时也可在 WebUI 看到机器。Codex 需要 `codex-acp`，Claude Code 需要 `claude-agent-acp`。执行机上报程序 ID 和可用状态，程序路径与设备凭据保留在本机。创建 Agent 时选择这台机器上已批准的程序。消息、定时任务等事件仍由原有 Agent 处理。

配对命令在前台保持连接。按 Ctrl+C 断开，配对记录仍然保留。用同一账号打开另一个终端，查看程序并管理授权。变更授权或程序检测结果会触发重连并中断活动任务，请先等任务结束。断开后可用最后一条命令重连。

```sh
lbctl runtime paired -o json
lbctl runtime trust codex --profile default
lbctl runtime trust codex --profile default --yes
lbctl runtime revoke codex --profile default --yes
lbctl runtime connect
```

管理多个连接时，在每条命令中指定 `--profile NAME`。`trust` 和 `revoke` 不带 `--profile` 时管理原生实例。lbctl 主目录下的私有目录 `paired/NAME` 存放连接文件 `connection.json`、会话、工作文件和用于配置模型服务的 `runtime-home`。程序以当前系统账号的权限执行，不互信的工作应使用独立账号。

脚本可用 `--code-stdin` 代替 `--code`，写入后关闭标准输入，避免配对码出现在命令历史或进程参数中。非交互配对默认不授予执行权限。明确批准多个程序可用 `--approve codex,opencode`。交换配对码时若发生断连，请先到 Core 确认配对状态。解除配对时，先在 WebUI 撤销，再执行 `lbctl runtime unpair --yes` 清除本机连接和授权。工作文件和模型服务配置将保留。


### 异机接入或显式配置

Core 需要支持运行时网关。由执行机主动连接 Core，只有回环地址可以用 HTTP。反向代理需放行 `/api/v1/runtimes/ws` 的 WebSocket 升级，以及 `/api/v1/runtimes/runs/` 下的二进制 HTTP 请求。

先在执行机安装 Agent，创建私有工作目录。将 `policy.json` 保存在工作目录之外。以 OpenCode 为例，替换为本机已存在的绝对路径。

```json
{"root":"/srv/langbot-projects","executables":{"opencode":"/opt/bin/opencode"}}
```

第一条命令显示程序、参数和摘要。核实后再加 `--yes` 保存信任。启动时从密钥管理器或仅本人可读的文件向标准输入传入工作区 API Key，避免在命令行中传递密钥。连接成功后，在 Core 选择 `runtime:desk/opencode`。

```sh
lbctl runtime trust opencode --policy policy.json -o json
lbctl runtime trust opencode --policy policy.json --yes
lbctl runtime --runtime-id desk --policy policy.json --endpoint https://core.example --api-key-stdin < /private/workspace.key
```

可用 `--workspace UUID` 指定工作区，`--once` 只处理一轮。修改策略后重启守护进程。断连会取消本机任务，重连后不重放。工作目录按 Core、工作区、Agent 和会话隔离。默认在策略文件旁的 `.lbctl-sessions` 中保存会话和独立 HOME。可用 `session_dir` 指定私有状态目录，或用 `agent_home` 指向只保存 Coding Agent 登录信息的独立目录。子进程具有本机账户权限，需要系统级隔离时请使用专用账户或沙箱。

每个连接最多接收 8 个运行，含排队中的请求。同一会话按接收顺序执行，不同会话可以并行。排队时仍可取消，截止时间不顺延。

内置 ACP 配置中，`codex` 使用 `codex-acp`，`claude-code` 使用 `claude-agent-acp`，`opencode` 使用 `opencode acp`，`gemini` 使用 `gemini --acp`，`kimi` 使用 `kimi acp`，`antigravity` 使用 `agy acp`。在 `executables` 中按命令名（如 `agy`）配置可执行文件的绝对路径。自定义配置可通过 `--spec manifest.json` 核对，例如 `{"id":"example","protocol":"acp-v1","command":"example","args":[]}`。未签名的启动参数有变动时需重新授权。签名模式通过 `public_keys` 按密钥 ID 配置 Base64 编码的 Ed25519 公钥，额外的配置 ID 写入 `harnesses`。签名覆盖示例字段顺序的紧凑 UTF-8 JSON。stdio MCP 只允许执行机在 `local_mcp` 中配置，Core 可传入 HTTP 或 SSE 服务。可选的 `line-v1` 协议仅处理文本。 可用 `lbctl runtime trust ID --spec ID.json --policy policy.json` 核对签名声明。加 `--yes` 后同一 ID 原有的未签名授权会被替换。请通过独立可信的发行渠道核实公钥。

签名模式信任本机策略列出的发行方。需要区分信任范围时请使用独立策略。Linux 上使用私有 CA 时，请将 `SSL_CERT_FILE` 或 `SSL_CERT_DIR` 设为仅含公有证书的绝对路径。守护进程会把这些路径传给子进程。若 Agent 过滤执行环境，请为 `lbctl run` 保留这些变量。macOS 和 Windows 请配置系统证书库。

未获信任的配置会在下载附件、启动子进程前被拒绝。签名无效时不会回退到无签名授权。程序非零退出、ACP 出错或令牌到期都会使本轮失败，守护进程可继续接收后续任务。`--once` 模式下本轮失败会返回非零退出码。

### 在运行中调用宿主资源

子进程获得短期令牌和本轮 `SKILL.md`。存在运行环境标记时，lbctl 仅提供运行命令、对应的 schema 和帮助。每次请求都由 Core 重新授权。用 `lbctl run resources list -o json` 查看本轮授权。调用前可用 `tool describe` 或 `workspace describe` 查询所选操作的参数定义。

文件路径相对于 `LBCTL_RUN_DIR`。默认将聊天附件自动下载到临时目录。可在 Agent 或 Chat 的运行器配置中开启 `on-demand-inputs`。执行机需声明 `input_on_demand` 能力。开启后，提示词中列出附件的 `ref`、元信息和生成的 `dest`。选择需要的附件，将原样取出的引用和目标路径作为两个参数传给 `lbctl run input read REF --dest DEST`。未选中的附件不会下载到执行机。请将项目产物保存在临时目录之外。Skill 文件按 `sha256-tree-v1` 核验后只读保存在本轮临时目录内。正常结束、失败和取消都会清理临时目录。Agent 主动复制或另存的文件由本机用户管理。

```sh
lbctl run resources list
lbctl run history list --json '{"limit":10}'
lbctl run knowledge list
lbctl run knowledge search --json '{"kb_id":"KB","query":"问题","top_k":5}'
lbctl run knowledge read --json '{"kb_id":"KB","chunk_id":"CHUNK","window":1}'
lbctl run knowledge read --json '{"kb_id":"KB","document_id":"DOC","offset":0,"limit":5}'
lbctl run knowledge edit --json '{"kb_id":"KB","arguments":{"file_id":"FILE","expected_version":2,"old_text":"before","new_text":"after"}}'
lbctl run skill list
lbctl run skill read NAME
lbctl run input read att-1 --dest .lbctl-inbox-EXAMPLE/01-input
lbctl run output upload report.pdf --upload-id report-v1
lbctl run interaction request --json '{"question":"Proceed?","options":[{"id":"yes","label":"Allow"},{"id":"no","label":"Deny"}]}'
lbctl run tool describe --json '{"name":"TOOL"}'
lbctl run tool call --json '{"name":"TOOL","arguments":{}}'
lbctl run workspace describe --json '{"operation_id":"OPERATION"}'
lbctl run workspace call --json '{"operation_id":"OPERATION","arguments":{}}'
lbctl run result read --json '{"result_ref":"REF","offset":0,"limit":8192}'
```

工具或工作区操作的结果过长时，用 `data.result_ref` 在本轮内分页读取完整 JSON。依次拼接每页的 `data.text`，下次请求使用 `data.next_offset`，直到游标为 null。偏移和长度按字符计算，默认每页 8192 个字符，最大 16384。未返回引用时请检查 `data.reason` 和预览，不要为了取回剩余内容重复执行原操作。

上传只登记临时文件。将回执中的 `data.file.id` 作为 `FILE_ID`，按任务要求和授权选择动作。

| `run resources list` 返回的授权 | 动作 |
| --- | --- |
| `output_reply` | `lbctl run reply files FILE_ID` 回复原会话。流水线返回 `queued` 表示等待加入最终消息。 |
| `output_commit` | 仅在明确要求发布时执行 `lbctl run output commit FILE_ID`，适用于没有会话回复目标的私有委派。接收人由 Core 的发布策略指定，提交时会再次检查授权。 |

回复和发布相互独立。两项都未授权时只返回文本，不上传文件。

直接回复时，若返回 `error.type=result_unknown` 和 `error.server_code=file_delivery_unconfirmed`（退出码 7），平台可能已经收到了文件。请先核对原会话，不要自动重发。

编辑文档需要明确授权。先读当前版本，确认 `old_text` 仅出现一次。写入成功后会立即发布并重建索引，版本冲突时需重新读取。检索的 `top_k` 范围为 1 至 100。分段读取每次指定 `document_id` 或 `chunk_id` 之一。

用 `--json -` 可从标准输入读取 JSON 对象。单个输出文件上限为 10 MiB。重试上传时，同一上传 ID 对应的文件名、类型和字节必须一致。消息投递结果不明时先核对原会话。

<a id="deployment"></a>

## 本机部署与升级

自动配置隔离的 Python 3.12 环境并安装最新稳定版 Core：

```sh
lbctl install
lbctl install --driver native --name mybot --port 5301 --yes
lbctl install --driver docker --name container --port 5302
lbctl upgrade --yes
lbctl update --check
lbctl update
```

默认使用原生运行，非交互安装也一样。终端内检测到 Docker Compose v2 和可连接的 daemon 时，向导提供「原生运行（推荐）」和 Docker 两个选项，回车选择原生；`--yes` 跳过提示。HTTP 端口被占用时会提供下一个空闲端口，提示文字随 `LANG` 切换中英文。`--version vX.Y.Z` 固定 Core 版本；`upgrade` 要求 `--yes`，不传版本时从 LangBot Space 查询最新稳定版，失败再查 GitHub。`update`（别名 `self-update`）更新的是 **lbctl**，不是 Core；包管理器安装的 lbctl 只提示对应升级命令。

新实例放在 `$LANGBOT_HOME/instances/<name>`，默认 `--name default`。`LANGBOT_HOME` 默认普通用户 `~/.langbot`、root `/opt/langbot`、Windows `%LOCALAPPDATA%\LangBot`。locator 中原有部署（包括 `~/.config/langbot/deployment`）继续可管理，不强制迁移。原生部署使用经过 SHA-256 校验的 uv 0.9.11，存于 `tools/uv/0.9.11`；受管 Python 存于 `tools/python`，Core 各版本独立放在 `venvs/vX.Y.Z`，不依赖或修改系统 uv/Python。可选依赖通过 `--extra seekdb,milvus,valkey` 安装。

原生服务由 systemd（非 root 使用 user unit）、launchd LaunchAgent 或 Windows ONLOGON 计划任务托管，不可用时退回后台进程和 pidfile。systemd user 模式可执行 `loginctl enable-linger` 保持退出登录后运行。日志存于 `instances/<name>/logs`，单文件上限 10 MiB，保留三份轮转日志。`start`、`stop`、`restart`、`status`、`logs -f`、`doctor`、`upgrade`、`uninstall` 按部署记录的 driver 分发。`doctor` 报告 Box 沙箱、stdio MCP 和音频能力所需工具是否缺失（分别为 Docker/Podman/nsjail、node+npx、ffmpeg）。

原生升级先准备新 venv，再停服备份数据（排除可重建的缓存和 venv），切换版本后检查 `/healthz`；检查失败自动恢复旧版本及数据。只保留最近三份备份。卸载默认保留数据和备份；显式 `--purge-data` 才删除数据。

Docker `uninstall --purge-data --yes` 先移除受管容器，再清理数据。宿主机用户无法删除容器创建的文件时，lbctl 使用部署的 Core 镜像启动禁用网络的临时 root 容器完成清理。`data/` 之外的备份仍会保留。清理失败会显示保留路径，供检查后使用提升的权限手动删除；数据中的符号链接和自定义 Compose 布局不支持自动清理。

Core 4.11.x 原生部署需要独占运行时端口 5401（插件调试）和 5410（Box）；安装和启动会拒绝端口冲突，包括 HTTP 端口与运行时端口重叠。多个实例同时运行请使用 Docker。HTTP 端口由 lbctl 管理：安装时通过 `--port` 指定；已有部署先执行 `lbctl stop`，修改 `deployment.yaml` 中的 `port` 和 `endpoint`，再执行 `lbctl start`。仅修改 Core 配置中的 `api.port` 不会改变受管端口。Webhook 地址只在首次生成 `data/config.yaml` 前初始化；之后启动保留用户配置的公网 `api.webhook_prefix`。

安装、升级时并发检查 PyPI 源是否有目标 wheel，并从实际下载地址读取最多 1 MiB 测速；原生安装最多依次尝试三个源。两种驱动的插件依赖都使用选中的源。`--pypi-index` 或 `LANGBOT_PYPI_INDEX` 锁定单一源，不回退。uv 和托管 Python 也使用真实下载文件测速；`--python-mirror` 或 `UV_PYTHON_INSTALL_MIRROR` 可跳过 Python 测速。Docker Hub 和公共镜像站一起测速，仍校验官方摘要、沿用已保存源并保留官方兜底。参见[镜像源说明](dev-docs/docker-image-sources.md)。`doctor` 展示选源结果。`--region` 与 `LANGBOT_REGION` 已弃用，不影响选源。

更新提示仅读取本地缓存，带超时的独立进程每日最多刷新一次；仅终端输出提示，JSON/YAML、`CI`、`LBCTL_NO_UPDATE_CHECK=1` 下不提示。`status` 使用缓存展示 lbctl/Core 当前及最新版本。`install --output json` 包含 `url`、`driver`、`instance_dir`、`version`、`name`、`region`、`service_manager`。

可以发现并登记多个本机 LangBot Compose 实例：

```sh
lbctl context list --discover
lbctl --endpoint http://127.0.0.1:15301 adopt \
  --dir /absolute/path/records/first --file /absolute/path/first/compose.yaml --project first
lbctl --endpoint http://127.0.0.1:15302 adopt \
  --dir /absolute/path/records/second --file /absolute/path/second/compose.yaml --project second
lbctl context add first --endpoint http://127.0.0.1:15301
lbctl context add second --endpoint http://127.0.0.1:15302
lbctl context list
lbctl context use second
lbctl status
lbctl stop
lbctl --context first status
```

`context list` 离线列出已保存的 context 及本机部署登记，展示匹配的 Compose project；加 `--discover` 才会只读检查本机 Docker Compose 项目，不自动接管或保存 context。无法读取或使用多个 Compose 文件的项目会列入 `skipped_projects`。发现后，通过 `adopt` 显式登记，每个实例使用不同的记录目录和 Compose project。登记后，`status`、`doctor`、启停、日志和升级会按当前 context / endpoint 匹配对应的本机记录，匹配不唯一时拒绝自动选择。

云端和本地实例统一用 `context use <name>` 切换，用 `--context <name>` 临时选择。切换不要求实例在线，临时选择不改变已保存的当前 context。显式参数和环境变量保持原有优先级。旧的单部署定位记录会在下次登记时迁移，保留原有本机兜底目录；接管另一实例不会改变当前 context。新登记格式不能由旧版 CLI 读取。

`install --driver docker` 支持独立 Compose project 和宿主机端口映射。默认仍为 `--project langbot-lbctl`、`--plugin-debug-port 5401` 和 `--adapter-ports 2280-2285:2280-2285`。安装多个实例时，为每套部署指定不同的 `--dir`、`--project` 和 HTTP `--port`。无须插件调试或入站适配器的测试实例，可关闭这些宿主机端口发布：

```sh
lbctl install --driver docker --version <vX.Y.Z> --dir /absolute/path/regression \
  --project regression --port 15301 --profile all \
  --plugin-debug-port 0 --adapter-ports none --dry-run
```

去掉 `--dry-run` 即可安装。需要插件调试或入站适配器时，可选择其他空闲宿主机端口：

```sh
lbctl install --driver docker --version <vX.Y.Z> --dir /absolute/path/second \
  --project second --port 15302 --plugin-debug-port 15402 \
  --adapter-ports 12280-12285:2280-2285
```

适配器映射支持逗号分隔的 `HOST:CONTAINER` 或等长端口范围，容器端口限于 `2280-2285`。可以只发布需要的端口，例如 `--adapter-ports 12280:2280,12283:2283`。预检只检查选中的宿主机端口和 Compose project，并拒绝重复映射。容器内部服务端口保持不变，生成的调试地址随宿主机调试端口同步调整。端口配置随部署记录保存，升级时保留；旧部署记录继续兼容。

`adopt` 将已有 Compose 部署登记为本机受管部署，不改变它的服务配置：

Docker 安装和 `adopt` 的 `--profile all` 包含 Box，不启动渲染器（新版 Compose 用 `default`，旧版用 `all`）。需要渲染器时使用 `--profile full`。

```sh
lbctl --endpoint http://127.0.0.1:5300 adopt \
  --file /absolute/path/docker-compose.yaml --project langbot --profile all
lbctl status
lbctl doctor
lbctl stop
lbctl start
lbctl restart
lbctl logs --follow --tail 100
```

要查看指定的本机部署，可以给 `status`、`doctor` 或 `logs` 传入部署目录，例如 `lbctl status --dir ./langbot`。

安装新的本机部署，或卸载部署并保留数据：

```sh
lbctl install --version <vX.Y.Z> --profile basic --port 5300
lbctl uninstall --yes
```

`lbctl upgrade` 升级 LangBot 服务镜像。CLI 安装和接管的部署都可使用相同命令：

```sh
lbctl upgrade --version <newer-vX.Y.Z> --dry-run -o json
lbctl upgrade --version <newer-vX.Y.Z> --yes -o json
```

可只读列出一个受管本机实例留下的备份，不连接 Docker 或 Core，不启动后台更新检查，也不更改文件：

```sh
lbctl upgrade backups --dir ./langbot
lbctl upgrade backups --name my-instance -o json
```

省略 `--dir` 和 `--name` 时，只用本地记录匹配所选 context；未选 context 则使用已登记的默认实例。Docker 条目按快照的部署身份归属，源版本来自 manifest。`manifest_payload_bytes` 仅合计清单所列文件的声明字节数，不含 manifest 自身和未列入的文件，不代表磁盘占用或完整性核验。元数据不可读、相互矛盾或超过 1 MiB 时，会在 `issues` 和 `partial` 明示，未知大小不显示为零。Native 条目仅报告实际观察到的 `data`、`failed-data` 目录；无 manifest 时版本、大小保持未知。只有匹配的当前升级状态才提供阶段、失败步骤和目标版本，不推断历史升级是否成功、是否可安全恢复或清理。

接管部署升级仅替换 `langbot`、`langbot_plugin_runtime` 和已有 `langbot_box` 的镜像；保留 Compose 的其他内容，包括端口、挂载、环境配置、注释和其他服务。升级先拉取并验证目标镜像，再停服，备份数据、Compose、存在的项目 `.env` 和实际部署记录，最后启动并验证版本。失败后的备份和升级现场会保留，可通过 `status`、`doctor` 检查。

如果 Docker 升级在切换版本前因备份检查或复制失败而停止，先解决备份问题，再用 `lbctl upgrade --dir DIR --version 原目标版本 --dry-run` 检查。原目标版本可从 `lbctl status --dir DIR -o json` 的 `data.runtime.details.upgrade.target_version` 查到。确认是同一部署后，用 `--yes` 重试。版本切换后的失败需要人工检查。

自动升级支持直接声明 `rockchin/langbot:<tag>` 的服务，数据完整位于 Compose 目录的 `data` 绑定目录，且使用本地 SQLite、Chroma 和 local storage。升级前会校验 Compose 配置、备份范围和版本；目标版本高于当前版本。`--dry-run` 显示升级计划，执行升级时验证目标镜像。接管后手动改变 Compose，需要再次执行相同目标的 `adopt`，明确确认新的资产摘要。

本机生命周期作用于部署实例；Bot、聊天、Skill 等资源仍通过下面同一套命令管理 context 对应的 Workspace。

已有实例完成 context 和 API Key 配置后即可管理资源，无须先接管 Docker。`adopt` 用于启停、部署日志和升级等本机管理。

人工使用时，帮助按用途分组，显示适用选项、必填项和常用示例。列表优先展示名称和状态，保留完整 ID；长名称在表格中缩略，过宽的表格按条目显示（可用 `COLUMNS` 指定显示宽度）。`-o json` / `-o yaml` 保留完整名称和结构化数据。资源列表支持 `--filter` 按名称或 ID 包含文本筛选，不区分大小写；这是客户端筛选，不减少服务端传输，也不自动选择重名资源。

```sh
lbctl bot list --filter my-bot
lbctl bot get <bot-id>             # 根据 event_bindings 查看关联的 Agent 或 聊天
lbctl model list --type llm --provider <provider-id>
lbctl model list --filter deepseek -o json
lbctl bot update --help            # 查看最小请求体示例和预检说明
lbctl schema --summary             # agent 先读简要命令索引
lbctl schema --command bot         # 按需读取整个命令组
lbctl schema --command 'bot update'
```

Shell 补全读取已保存的 context 和静态枚举，不请求远端资源。人工终端中的耗时命令会在 stderr 显示等待时间；重定向输出和 JSON/YAML 模式保持安静。操作结果区分预检、已提交、已验证和隐藏字段未验证；部分结果及退出码保持原有语义。适用时，`meta.next_steps` 提供保留连接选择的下一步命令参数，人工输出会显示可复制命令。

<a id="resources"></a>

## 管理资源

复杂请求体使用 JSON 或 YAML 文件，具体字段与对应 LangBot HTTP 接口一致。`--file -` 表示从 stdin 读取。

### Bot 与 聊天

```sh
lbctl bot list
lbctl bot get <uuid>
lbctl bot create --file bot.yaml
lbctl bot update <uuid> --file bot.yaml
lbctl bot delete <uuid> --yes

lbctl pipeline list
lbctl pipeline get <uuid>
lbctl pipeline apply --file pipeline.yaml
lbctl pipeline copy <uuid>
lbctl pipeline delete <uuid> --yes
```

`pipeline apply` 通过 `uuid` 更新已有聊天，省略 `uuid` 会新建聊天。更新时，需要提交所改动的每个 `config` 一级配置段的完整内容。例如，只提交 `config.ai` 中的知识库列表，可能会清除同段中的模型和提示词。`--dry-run` 仅检查前置条件。

### Knowledge Base

可用 `knowledge-base file get <kb-id> <document-id>` 查看单个文档；这里的 ID 是文档 `uuid`（或进度记录中的 `document_uuid`），与上传 `file_id`、`artifact_id` 不同。JSON/YAML 在 `data.file` 保留文档字段，人工输出显示可见名称、UUID 和状态。失败、中断、缺失或未来新增的状态仍是文档数据，不会将读取成功改判为失败。命令只发一次带 UUID 过滤的文档查询，拒绝重复身份及响应中明确矛盾的归属。旧 Core 若忽略过滤，仅接受现有限长响应中的唯一匹配行；响应超限或无法确认时返回错误，不再请求全量列表。命令不读取本地进度文件，也不改变入库状态；成员可用 `--as-member`，沿用现有读取权限。

```sh
lbctl knowledge-base list
lbctl knowledge-base get <uuid>
lbctl knowledge-base references <uuid> --limit 25 -o json
lbctl knowledge-base create --file knowledge-base.yaml
lbctl knowledge-base update <uuid> --file knowledge-base.yaml
lbctl knowledge-base retrieve <uuid> --file query.yaml
lbctl knowledge-base file list <uuid>
lbctl knowledge-base file get <kb-id> <document-id>
lbctl knowledge-base file delete <uuid> <file-id> --yes
lbctl knowledge-base delete <uuid> --yes
```

`knowledge-base references` 列出已保存的 Chat 和 Agent 配置、工作流的知识库节点和 Agent 节点，以及指向这些资源的 Bot 事件路由。无法判断的目标会单独标明。把返回的 `next_offset` 传入 `--offset` 即可读取下一页。实际运行可能选择其他资源。

对支持版本管理的 LangRAG 知识库，先从 `kb file list` 获取文件 ID，再读取当前版本。小范围修改优先使用 `edit`，原文必须恰好匹配一处，其他内容会保留。

```sh
lbctl kb document create <kb-id> --name faq.md --file faq.md --yes
lbctl kb document get <kb-id> <file-id> -o json
# change.json 的内容为 {"old_text":"14 天","new_text":"30 天"}
lbctl kb document edit <kb-id> <file-id> --expected-version 1 --file change.json --dry-run
lbctl kb document edit <kb-id> <file-id> --expected-version 1 --file change.json --yes
lbctl kb document versions <kb-id> <file-id>
lbctl kb document version <kb-id> <file-id> 1
lbctl kb document restore <kb-id> <file-id> 1 --expected-version 2 --yes
```

需要替换全文时，使用 `save` 并指定 `--file faq.md --expected-version <当前版本号> --yes`。文件路径可用 `-` 从标准输入读取。冲突时 CLI 返回退出码 6，请重读最新版本，合并变更并确认原文唯一匹配后再提交。恢复历史版本会追加一个新版本。创建或保存文档时，UTF-8 Markdown 最多 4 MiB。包含转义字符和其他字段的完整 JSON 请求最多 10 MiB。正文和写入回执的响应上限为 25 MiB，以容纳 JSON 转义。

创建、保存、编辑和恢复文档时，Core 会同步更新索引。CLI 默认等待 21 分钟，可以通过 `--timeout`、`LANGBOT_TIMEOUT` 或上下文配置指定时长。如果未收到写入回执，请先用 `lbctl kb document versions <kb-id> <file-id>` 核对版本，避免重复写入。

上传文档、提交入库并等待任务结束：

```sh
lbctl knowledge-base ingest <uuid> --file ./document.pdf --wait
```

如果上传文档时 Core 已返回 `artifact_id`，可以用它将已有内容入库并获取任务 ID。Core 接受同一 Workspace 中由当前账户或 API Key 持有的普通上传文档。ZIP 请先解压，再用 `--dir` 导入。

普通文件入库会保留 Core 确认上传回执中可选的原件 `artifact_id`，它与上传 `file_id`、文档 UUID 和入库 `task_id` 不同。人工输出及 JSON/YAML 均会显示（单文件为 `data.artifact_id`，批量和进度记录为 `data.files[].artifact_id`），后续入库失败时也会保留。旧版 Core 或非持久化上传可能不返回此 ID。保留回执不增加请求，也不会自动将 Artifact 再次入库；需要时显式使用 `--artifact`。

```sh
lbctl knowledge-base ingest <uuid> --artifact <artifact-id> --wait
```

可重复指定 `--file`，或用 `--dir` 递归导入整个目录；二者也可合用，重复路径只提交一次：

```sh
lbctl knowledge-base ingest <uuid> --file ./guide.pdf --file ./faq.md --wait
lbctl knowledge-base ingest <uuid> --dir ./documents --dry-run
lbctl knowledge-base ingest <uuid> --dir ./documents --wait
```

目录扫描跳过点开头的文件、目录和符号链接；每个文件受现有 10 MiB 上传限制约束（含请求元数据）。CLI 先检查全部本地路径，再按顺序上传和提交；`--wait` 逐个等待任务，`--wait-timeout` 对每个文件分别计时。JSON/YAML 的批量结果在 `files` 保留各文件的状态、文件 ID、任务 ID 和错误，并在 `summary` 汇总；人工输出显示同样的逐文件结论。不加 `--wait` 只表示任务已提交。

已确认的单文件失败会继续处理其他文件。提交结果未知、等待未完成、鉴权或权限等目标级错误会停止后续提交，保留已完成和未开始项，并返回非零退出码。默认调用重复执行会重新上传。可以用 `--file archive.zip` 提交压缩包，Core 会返回其中一个文档的任务 ID。要确认所有文档都已完成入库，请先解压，再执行 `lbctl knowledge-base ingest <uuid> --dir ./documents --wait`。

通过持久化进度记录，可在 CLI 重启后继续同一组入库文件。

```sh
lbctl knowledge-base ingest <uuid> --dir ./documents --journal ./ingest.json --wait
lbctl knowledge-base ingest <uuid> --dir ./documents --journal ./ingest.json --resume --wait
```

记录包含实例、Workspace、知识库、解析器、相对文件路径、大小、SHA-256、上传文件 ID、稳定文档 UUID、任务 ID 和确认阶段，仅保存进度。每次上传和提交均先持久化意图，成功后保存证据，通过原子替换和跨进程锁保护。已有记录需使用 `--resume`，恢复时要求完整文件组、内容、解析器和目标一致。

新版 CLI 可恢复 v1 和 v2 进度记录。只有确认上传回执包含可用 `artifact_id`、需要保留该 ID 时，记录才从 v1 升级为 v2；未收到可用 ID 时仍写 v1。旧 CLI 可读取 v1，含原件回执的 v2 记录需要新版 CLI。恢复旧 v1 记录会复用已确认上传，不会为了获取 Artifact ID 而重新上传。

恢复时保留已完成文档，复用已确认上传。已提交和结果未知的提交通过知识库文档的 `file_name` 核对原上传 ID，绑定稳定文档 UUID 后优先核对该 UUID。记录模式按上传 ID 轮询匹配的文档记录，Core 重启后任务 ID 可能复用。旧版 Core 可能返回全部文档。若响应超过 CLI 的 1 MiB 上限，请保留进度文件，更新 Core 后用 `--resume` 继续。缺少确认上传 ID、对应文档缺失或提交存在歧义时，会保留记录并以未确定结果退出。此模式需要 `knowledge_base.file.list`，输入采用独立文档，ZIP 请先解压。进度文件与锁文件放在 `--dir` 内时会自动排除。`--dry-run` 校验计划，不创建进度记录。

#### 检索效果回归

创建 `cases.yaml`，为每条用例提供稳定 ID 和命中断言。

```yaml
top_k: 5
cases:
  - case_id: installation
    query: 如何安装 LangBot？
    expect:
      text_contains: docker compose
      metadata: {source: install.md}
  - case_id: refund-policy
    query: 退款规则是什么？
    top_k: 3
    expect: {id: policy-chunk-42}
```

```sh
lbctl knowledge-base evaluate <uuid> --cases cases.yaml -o json > before.json
lbctl knowledge-base evaluate <uuid> --cases cases.yaml --baseline before.json
```

每条用例使用 `resource.view` 权限发起一次检索。`top_k` 默认 5，CLI 同时按返回顺序限制断言范围。同一条检索结果必须满足所有已给出的断言。`text_contains` 按大小写敏感的子串匹配文本内容，`id` 精确匹配结果 ID，`metadata` 按给出的键和值递归匹配，元数据数组按顺序精确匹配。

报告为每条用例保留 `passed`、`failed`、`error`、`cancelled` 或 `not_started` 状态。命中率等于通过用例数除以已成功执行检索的用例数，空结果计为未命中。`empty_result` 标识空结果，`score_missing_count` 统计返回条目中缺少 score 或 score 为 null 的数量。断言失败时退出码非零。服务错误与取消会保留已完成和剩余用例的记录。

基线接受本命令的 JSON 结果封套，也接受断言失败的历史结果。执行检索前会核对实例、Workspace、知识库、用例 ID、查询、断言及实际 top-k。允许调整用例顺序。对照结果列出改善、退化、稳定的用例，执行不完整的条目标记为 `not_comparable`。两次成功执行检索的用例集合一致时才给出命中率变化，否则该字段为 null。

成员会话使用当前 Workspace 返回的实例身份。基线对照要求两次结果均含已确认的实例及 Workspace，并在发起检索前完成核对。旧版成员响应缺少实例身份时仍支持独立评估。入库进度记录模式要求在上传前确认实例身份。

### Provider 与 Model

下线大模型前，用 `lbctl model chats <uuid>` 查看当前工作区中将它设为主模型或回退模型的聊天流程。模型已删除时，仍可用原 UUID 查找残留引用。若有流程无法判断，`-o json` 会返回 `complete: false`，相应行的 `role` 为 `unknown`。查询范围仅限可见流程的已保存配置，不含 Agent、工作流和会话临时切换。

```sh
lbctl provider list
lbctl provider get <uuid>
lbctl provider create --file provider.yaml
lbctl provider update <uuid> --file provider.yaml
lbctl provider scan-models <uuid> --type llm
lbctl provider delete <uuid> --yes

lbctl model list
lbctl model list --type llm --provider <provider-uuid>
lbctl model get <uuid> --type llm
lbctl model chats <uuid>
lbctl model create --type llm --file model.yaml
lbctl model update <uuid> --type llm --file model.yaml
lbctl model test <uuid> --type llm
lbctl model test --type embedding --file draft.yaml --dry-run
lbctl model test --type embedding --file draft.yaml
lbctl model delete <uuid> --type llm --yes
```

Model 类型支持 `llm`、`embedding`、`rerank`、`asr` 和 `tts`。Provider 和 Model 输出使用服务端脱敏和客户端字段筛选。模型扫描提供结构化结果。

指定模型 UUID 时，`model test` 调用已保存的模型。已保存的 LLM 还支持用文件传入 `{"extra_args":{"temperature":0.3}}`。省略 UUID 可以直接测试草稿，草稿不会保存。实测会调用供应商，可能产生费用。`--dry-run` 只检查输入和连接，不调用供应商。

测试草稿需要在绑定的 Workspace 中具备 `provider_secret.manage` 权限。测试已保存的模型还需要 `resource.view` 才能读取所选模型。

使用内嵌供应商时，草稿需要 `name` 和 `provider` 对象。在对象中填写 `requester`（例如 `openai-chat-completions`）、端点 `base_url` 和该端点所需的凭据。嵌入和重排模型使用内嵌供应商。ASR 和 TTS 也支持 `{"name":"my-model","provider_uuid":"<已保存的供应商 UUID>"}`。对已登录的 Codex LLM，可指定对应的供应商 UUID，由 Core 使用已登录的身份。CLI 不读取已保存的供应商凭据。

### Plugin 与 Skill

```sh
lbctl plugin list
lbctl plugin get <author> <name>
lbctl plugin config get <author> <name>
lbctl plugin config update <author> <name> --file config.yaml
lbctl plugin install github --file plugin.yaml --wait
lbctl plugin github refs https://github.com/acme/plugins
lbctl plugin install github acme/plugins --branch staging --subdir plugins/search --wait
lbctl plugin install marketplace --file plugin.yaml --wait
lbctl plugin install local --file plugin.zip --wait
lbctl plugin upgrade <author> <name> --wait
lbctl plugin restore <author> <name> --dry-run
lbctl plugin restore <author> <name> --yes --wait
lbctl plugin logs <author> <name>
lbctl plugin webhooks <author> <name>
lbctl plugin delete <author> <name> --yes --wait

lbctl skill list
lbctl skill get <name>
lbctl skill preview <name>
lbctl skill file list <name>
lbctl skill file read <name> <path>
lbctl skill file write <name> <path> --file content.md
lbctl skill file write <name> <path> --file content.md --base-revision <revision>
lbctl skill package get <name> -O skill.zip
lbctl skill install github --file skill.yaml
lbctl skill install upload --file skill.zip
lbctl skill install upload --dir ./my-skill --dry-run
lbctl skill install upload --dir ./my-skill
lbctl skill push <name> --dir ./my-skill --base-revision <revision> --dry-run
lbctl skill push <name> --dir ./my-skill --base-revision <revision>
lbctl skill delete <name> --yes
```

恢复 Skill 时，复制目标版本的完整 SHA，将 `current_revision` 作为 `--base-revision`。默认每页最多显示 25 个版本，按 SHA 排序。时间列表示 Core 首次存储该内容的时间，包含导入记录。若 `next_after_revision` 有值，传给 `--after-revision` 可继续翻页。如果实例无法列出历史版本，可使用此前从 `skill get` 或 `skill push` 保存的版本号。

先用 `--dry-run` 核对文件变更。支持 `skill.revision.restore` 的 Core 会直接切换到保留的版本，lbctl 再回读当前 SHA。对旧版 Core，lbctl 先预演重新导入保留的 ZIP（最大 10 MiB），只有预演所得 SHA 与目标完全一致时才发布。如果当前版本已被他人更新，恢复会停止。

```sh
lbctl skill revisions demo
lbctl skill revisions demo --after-revision <next_after_revision> -o json
lbctl skill restore demo --revision <旧版本> --base-revision <当前版本> --dry-run
lbctl skill restore demo --revision <旧版本> --base-revision <当前版本> --yes
```

升级应用市场插件时，`upgrade --wait` 会回读运行版本、初始化状态和组件数量。需要新权限时，命令以非零状态退出并给出权限查看命令。加上 `--confirm-permissions` 会授予该插件声明的全部权限并等待初始化。版本相同时会在结果中标明。

Skill 安装的 `--dry-run` 调用服务端预览，不产生安装。Plugin 安装、升级和删除可用 `--wait` 跟踪异步任务。

当 `plugin get` 显示插件因闲置卸载（`tombstoned`）时，`plugin restore` 可单独恢复该插件，沿用原有配置、权限和启用设置。预演只检查目标，不启动任务。使用 `--wait` 可回读验证。原先关闭的插件会保持关闭。使用 API Key 时，Core 需声明 `plugin.restore` 能力。

`skill install upload --dir` 将本地目录打包，保留相对路径和普通隐藏文件，跳过 `.git`，拒绝符号链接，并按现有 10 MB ZIP 上传上限检查。`--file` 和 `--dir` 选择其中一项。

`skill push` 用本地完整目录更新已有 Skill，包含二进制资源和可执行权限。目录中缺少的文件会从新发布版本删除。编辑前读取当前修订，并显式传入 `--base-revision`，`SKILL.md` 中的 `name` 必须与命令参数一致。`--dry-run` 校验包，列出新增、修改、删除的路径、预计修订及发布权限。发布需要 `resource.manage` 和 `resource.view`，随后读取并验证发布修订。发生修订冲突时，请查看并合并最新包后重试。Core 需要声明 `skill.package.preview` 与 `skill.package.publish` 能力。

Core 提供修订号时，Skill 查询会返回 `revision`。基于先前读取内容编辑时，文件写入可传 `--base-revision`，更新请求可带 `base_revision`。发生冲突返回 `skill_revision_conflict`，请读取最新内容、合并修改，再携最新修订号重试。省略修订号时，CLI 在写入前读取当前修订。导出大包时使用 `skill package get <name> -O skill.zip`。若 Core 提供 ZIP 校验和或大小，lbctl 会先核对再替换目标文件，并在输出中保留发布信息和实际保存的字节数。

从分支安装时，使用 `OWNER/REPO --branch REF`。Core 会通过实例配置的 GitHub 下载源获取分支。插件位于仓库根目录时可省略 `--subdir`。`--wait` 完成后，可用 `lbctl plugin permissions get <author> <name>` 审阅已安装插件的权限。

从 GitHub Release 安装时，使用 `--file` 提供 `owner`、`repo`、`release_tag`，以及 `release_id`/`asset_id` 或 `asset_url`。链接输入会由 CLI 查询 GitHub release 并转换成与 WebUI 一致的 ID 请求；GitHub 查询与 Workspace 鉴权分离，dry-run 执行前置检查。示例：

```yaml
owner: langbot-app
repo: langbot-plugins
release_tag: 0.0.1.alpha.1
asset_url: https://github.com/langbot-app/langbot-plugins/releases/download/0.0.1.alpha.1/langbot-team-GoogleSearch-0.1.2.lbpkg
```

插件配置更新在受限时间内等待重载后的回读；删除命令支持清理运行中和启动失败的插件安装。

### MCP Server

```sh
lbctl mcp-server list
lbctl mcp-server get <name>
lbctl mcp-server create --file server.yaml
lbctl mcp-server update <name> --file server.yaml
lbctl mcp-server test <name> --wait
lbctl mcp-server test --file server.yaml --wait
lbctl mcp-server resources <name>
lbctl mcp-server resource-templates <name>
lbctl mcp-server resource-read <name> --file request.yaml
lbctl mcp-server logs <name>
lbctl mcp-server delete <name> --yes
```

指定服务器名称会测试已保存的连接。保存新地址前，可以先用 `--file` 测试包含 `name`、`mode` 和连接参数的草稿文件。

```yaml
name: staging
mode: remote
extra_args:
  url: https://mcp.example.com/mcp
```

即使草稿写了 `enable: false`，测试也只在探测期间启用临时副本。原有的 `test _ --file server.yaml` 用法同样支持草稿测试。

## 写入与任务

写操作会依次核对已保存 context、Workspace 绑定、实际身份、权限、capability 和必要的资源前提。通用规则如下：

- `--dry-run` 执行前置检查；Skill 安装使用服务端预览。
- 删除必须显式提供 `--yes`。
- 可验证的写入会在完成后回读资源。
- 请求结果无法确认时返回 `result_unknown`，便于核查后决定下一步。
- 多步操作保留已经产生的资源或 `task_id`，便于跟踪执行进度。

Bot/聊天 读取保留普通配置，凭据使用 `***` 脱敏。创建、更新和 聊天 复制会回读核对可观察字段，不一致时返回 `verification_failed`。`verification.observable_fields_match` 表示核对结果，`unverified_fields` 列出被隐藏的字段；只有所有核对字段都可验证且一致时，`verified` 才为 true。Bot 更新会为完整的 `***` 占位符保留原凭据，无法安全恢复的占位符会在更新前被拒绝。

异步任务也可以单独查询：

```sh
lbctl task list
lbctl task list --type <type> --kind <kind>
lbctl task get <task-id>
lbctl task get <task-id> --wait --wait-timeout 10m
```

本地等待超时后，可以用 `task get` 查看进度。如果 lbctl 报告 `task_identity_changed`，说明 Core 已将这个编号分给另一项任务，请查看相关资源的实际状态，确认原操作的结果。

## 隐私

lbctl 不上报任何数据，也不发送遥测请求。它只在调用你自己的 LangBot 的现有请求中附带客户端标识（`lbctl/<版本> (<系统>/<架构>)`）和规范命令路径，不包含参数或 flag 值。受管部署会写入 `LANGBOT_DEPLOY_SOURCE=lbctl` 和 `LANGBOT_DEPLOY_TOOL_VERSION`，升级时更新 CLI 版本并保留其他自定义环境变量。Core 侧遥测由 `space.disable_telemetry` 统一控制。

## 受控 API 入口

`api get/post` 调用内置 registry 已登记的操作：

```sh
lbctl api get '/api/v1/system/tasks?kind=plugin'
lbctl api post '/api/v1/knowledge/bases/<uuid>/retrieve' --file query.yaml
```

Provider/Model 管理、安装、测试和其他敏感操作必须使用专用命令。`raw` 仅保留 `/api/v1/system/info` 的兼容读取。

<a id="automation"></a>

## 输出与检查

默认输出便于人工阅读的简洁视图；自动化可使用 `-o json` 或 `-o yaml` 获取完整结构化结果。成功和错误结果写入 stdout，诊断信息写入 stderr。

`status` 默认显示当前环境摘要，仍保留身份不匹配与升级恢复警告。在同一条命令后加 `-o json` 或 `-o yaml`，可查看完整实例/Workspace ID 和部署路径。能力清单已获取不代表全部操作受支持，具体支持状态通过 `capabilities` 查看。

| 退出码 | 含义 |
|---|---|
| 0 | 成功 |
| 2 | 输入或配置错误 |
| 3 / 4 / 5 | 凭据错误 / 权限不足 / 未找到 |
| 6 | 前提未满足或冲突 |
| 7 | 网络、TLS、超时或取消 |
| 8 | 接口或协议不兼容 |
| 9 | 部署需要恢复处理 |
| 10 | 未分类服务端或内部错误 |

```sh
make check
make cross-build

# 对运行中的 Core 做只读诊断。
LBCTL_TEST_ENDPOINT=http://localhost:5300 \
  go test ./internal/integration -run TestLiveCore -v
```

`make cross-build` 生成 macOS、Linux、Windows 的 amd64/arm64 二进制及 `dist/checksums.txt`。

面向 Agent 的命令发现与 shell 补全：

```sh
lbctl schema
lbctl schema --command plugin.install.github
lbctl completion bash
```

## RAG 配置发现

这些命令需要 Core 声明对应 capability，并要求 `resource.view` 权限；可用 `-o json` 或 `-o yaml` 输出。

```sh
lbctl knowledge-engine list
lbctl knowledge-engine creation-schema author/engine -o yaml
lbctl knowledge-engine retrieval-schema author/engine -o json
lbctl knowledge-parser list --mime-type application/pdf
```

从引擎列表选择 `plugin_id`；creation schema 定义创建知识库的参数，retrieval schema 定义检索参数。随后使用 `knowledge-base create`、`ingest`、`retrieve` 命令完成入库和检索。

## 聊天 扩展绑定

```sh
lbctl pipeline extensions get PIPELINE_UUID -o json
```

`pipeline extensions update PIPELINE_UUID --file extensions.yaml` **完整替换**绑定，以下八个字段全部必填。先用 `extensions get` 查看当前绑定与可选资源，在请求中保留所有仍需使用的项。更新成功后自动回读核对，`--dry-run` 检查参数与前置条件。

以下示例会清空四类显式绑定并关闭全部启用开关。

```yaml
bound_plugins: []
bound_mcp_servers: []
bound_skills: []
bound_mcp_resources: []
enable_all_plugins: false
enable_all_mcp_servers: false
enable_all_skills: false
mcp_resource_agent_read_enabled: false
```

空数组配合 `enable_all_*: false` 表示不绑定该类扩展；设为 `true` 则启用该类全部可用扩展。插件项使用 `{author: author, name: plugin}`，MCP Server 填 `available_mcp_servers` 中的 `uuid`，Skill 填 `available_skills` 中的 `name`。MCP Resource 项例如 `{server_uuid: SERVER_UUID, uri: "docs://guide"}`。`mcp_resource_agent_read_enabled` 控制 Agent 列举、读取 MCP 资源及将绑定资源放入上下文。

更新要求 `resource.manage` 和 `resource.view` 权限，以及 Core 对应 capability。

## 聊天 单轮试运行

```sh
lbctl pipeline run PIPELINE_UUID --message '请根据知识库回答这个问题' --timeout 2m -o json
```

试运行要求 `runtime.operate` 和 `resource.view` 权限；会实际调用模型和配置的工具。每次新建会话，不复用之前的历史。返回回复、会话 ID、查询 ID 和可用的消息 ID；执行失败返回非零退出码。

Core 最多等待 60 秒，CLI 默认给试跑请求留出两分钟接收回执。可通过 `--timeout`、`LANGBOT_TIMEOUT` 或当前 context 的超时设置调整等待时间。试跑失败时，可用 `lbctl monitoring message MESSAGE_ID` 查看回执中的消息。若 Core 等待超时并返回了会话 ID，可用 `lbctl monitoring messages --pipeline PIPELINE_UUID --session SESSION_ID` 查询。结果为空时，执行状态仍然未知。若连接在收到回执前中断，可先按聊天和时间查找监控记录，再决定是否重新试跑。

服务端需要声明 `pipeline.run` capability；可用 `--dry-run` 检查前置条件。

## 应用运行记录诊断

通过当前 API Key 所属 Workspace 查询运行记录、失败消息详情及调用错误，需要 Core 对应 capability。

```sh
lbctl monitoring errors --pipeline PIPELINE_UUID --limit 20
lbctl monitoring messages --pipeline PIPELINE_UUID --start-time 2026-09-16T10:00:00+08:00 --end-time 2026-09-16T10:05:00+08:00
lbctl monitoring messages --session SESSION_ID --limit 20
lbctl monitoring message MESSAGE_ID
lbctl monitoring session SESSION_ID
lbctl monitoring llm-calls --pipeline PIPELINE_UUID
lbctl monitoring tool-calls --session SESSION_ID
lbctl monitoring embedding-calls --knowledge-base KB_UUID
lbctl monitoring sessions --active true
lbctl monitoring trace --bot BOT_UUID --session SESSION_ID --since 2h -o json
lbctl monitoring watch --bot BOT_UUID --since 15m
lbctl monitoring watch --bot BOT_UUID --start-time 2026-11-18T00:00:00Z --timeout 1h -o json
```

`monitoring trace` 汇总指定 Bot、会话的消息、执行、路由证据、模型与工具调用、生成输出和平台投递，沿明确记录 ID 关联并排空执行详情的各个分页。报告提供状态、错误和原始记录定位，可使用定位中的 operation/input 查看完整详情。`--since` 指定回溯窗口，关联详情保留完整记录链。默认读取可访问的会话历史，`--timeout` 限定收集时长。

顺序可确认时，`first_error` 指向时间最早的已证实失败记录。失败时间未知或最早记录同时间时返回 `first_error=null`、`error_ordering=undetermined`。`errors` 保留全部已证实失败，无时间证据另列于 `unordered_errors`。缺少失败时间、legacy_context、关联缺失、查询中变更或删除以及分页不完整会列入 `issues`，返回 `partial=true` 和非零退出码。生成输出与平台投递分别呈现，无关联的历史回复列为 `session_context`，相关记录保留执行标识并以 `record_source` 区分记录命名空间。

运行记录查询要求 `resource.view`。列表支持 `--limit 1..500` 和 `--offset`，Core 可进一步限制；`--start-time`、`--end-time` 使用 ISO 8601 时间。可用筛选条件见各命令 `--help`。

`monitoring watch` 以 source、ID 区分新增执行和观测到的变化。初轮按 `--since`（默认 `15m`）或绝对 `--start-time` 回放，后续完成的列表扫描使用滚动 15 分钟窗口。已跟踪的活动执行继续接受有预算的详情读取，可在创建时间移出列表窗口后更新终态和迟到回复。Agent 账本状态与直接记录的投递证据分别呈现，聊天 账本状态为 `unknown`。`delivery_status` 以 `unknown`、`recorded_success`、`recorded_failure`、`mixed` 表示，JSON/YAML 提供原始记录定位。

默认持续观测到 Ctrl+C，HTTP 请求保留配置的超时，显式全局 `--timeout` 限定值守总时长。轮询默认 `5s`，每轮固定结束时间和首批列表总量，最多读取 `--max-pages` 页列表（默认 `10`，每页 100 条），最多发出 `--max-details` 次投递详情请求（默认 `20`）。详情工作公平轮转，较长投递历史的分页游标跨轮保留。近期执行包含已有回复的执行，会在记录的结束时间后持续复查投递 15 分钟，缺少结束时间时按创建时间计算。活动执行在请求预算内继续观测。报告包含 `delivery_watch_until`、`delivery_watch_expired`、当前 `scan_start_time`、待查工作和截断计数。

缓存最多保留 `min(max-pages, 10) * 100` 个执行，每个执行最多保留 1000 条投递记录。容量漏证、分页缺失和来源请求失败返回 `partial=true`。明确观察窗口外的终态自然退休计入过期、淘汰计数。`last_complete_start`、`last_complete_end` 表示已完成的快照窗口。JSON 输出信封流，YAML 输出独立文档，包含执行变化、每轮进度和最终汇总。Ctrl+C、超时返回非零结果及可继续执行的命令。使用打印的 `--start-time` 重启会回放该窗口，可能重复此前观测。暂态读取失败会使用保留的窗口重连，并在当前进程内去重。输出反映轮询时观测到的执行和投递记录。

## Sandbox 配置与诊断

工作区沙箱配置使用 Core 的 `workspace.sandbox.get/update/reset/check/test` 能力。

```sh
lbctl sandbox config get --refresh
lbctl sandbox config update --file sandbox.yaml --dry-run
lbctl sandbox config update --file sandbox.yaml --yes
lbctl sandbox config reset --dry-run
lbctl sandbox config reset --yes
lbctl sandbox config check --file e2b.yaml --e2b-api-key-env E2B_API_KEY
lbctl --timeout 2m sandbox config test --file e2b.yaml --e2b-api-key-env E2B_API_KEY --yes
```

`sandbox.yaml` 示例：

```yaml
backend: docker
limits:
  timeout_sec: 60
  max_sessions: 2
```

保存请求支持 `backend: docker/e2b/nsjail`，以及可选的 `e2b` 和 `limits`。`e2b` 可填写 `api_url`、`sandbox_url`、`template` 和 `api_key`；推荐用 `--e2b-api-key-env` 注入密钥，或通过 `--file -` 从 stdin 提供请求体。不要同时从请求体和环境变量选项提供 E2B 密钥。Workspace 的 `--api-key-stdin` 仍然可用，但不能与 `--file -` 共用 stdin。查询只展示 `api_key_configured`，CLI 不把密钥写入 context。省略密钥时的保留规则及更换地址是否必须提供新密钥，由 Core 校验。

`e2b.yaml` 的检查/测试请求形如 `{"e2b":{"api_url":"https://api.example.com","sandbox_url":"https://sandbox.example.com","template":"base"}}`；也可以省略文件，检查或测试服务端当前的 E2B 配置。`check` 不保存、不创建沙箱；显式 `test --yes` 会消耗 E2B 配额并可能计费，由 Core 创建临时沙箱、执行验证命令并清理。HTTP 200 不代表测试成功；创建、执行或清理未确认成功都会返回非零退出码并保留后端诊断。CLI 不自动重试这些操作。

如果 Core 提供平台沙箱，可向 `check` 传入 `{"e2b_source":"platform"}` 检查连通性。向 `update` 传入 `{"backend":"e2b","e2b_source":"platform"}` 即可切换并保留工作区的自有密钥和资源限制。选择平台时请省略 `e2b` 和密钥。将 `platform` 换为 `workspace` 可复用已保存的自有连接。

平台沙箱仅支持 `check`。`test` 需要确认实际执行和清理才会成功。显式选择 `workspace` 试跑或传入 `e2b` 草稿时，请用 `--e2b-api-key-env` 指定密钥，避免回退到部署密钥。省略来源时沿用 Core 的默认行为。

`reset --yes` 清除工作区的后端、E2B 凭据和资源限额覆盖，让新任务继承部署默认值，并独立回读验证结果。`reset --dry-run` 检查执行前提。

查询要求 `workspace.view`。保存、重置、检查和测试要求 `workspace.update`。保存和重置还要求 `workspace.view` 和查询能力，以独立回读验证提交字段。隐藏密钥只确认是否已配置。保存仅影响新任务，既有任务和 MCP 连接保留原配置快照。

限制字段包括 `timeout_sec`、`idle_ttl_sec`、`max_sessions`、`cpus`、`memory_mb`、`pids_limit`、`workspace_quota_mb`。先用 `config get` 查看 `limit_caps`、各后端的 `limit_capabilities` 和平台策略；CLI 按服务端上限及支持能力检查，最终配置语义由 Core 决定。`--dry-run` 不保存或创建测试沙箱，也不代表完整的服务端业务校验已通过。本功能要求具备对应接口的 Core 及配套 Box SDK/Runtime；旧版本会返回能力或兼容性错误。

```sh
lbctl sandbox status
lbctl sandbox sessions
lbctl sandbox errors
```

Sandbox 查询只读当前 Workspace：状态要求 `resource.view`，会话和错误要求 `audit.view`。托管 sandbox 使用服务端准入检查；状态保留 `enabled`、`available` 和服务端状态说明。

需要 Core 声明对应 capability；支持 `-o json` 和 `-o yaml`。`enabled: false` 表示未启用，`enabled: true` 且 `available: false` 表示不可用。

## 通用操作命令

新增命令统一调用 `POST /api/v1/operations/<id>`，流式调用使用 `/<id>/stream`。执行前检查 `operation.invoke`（流式还检查 `operation.stream`）；旧版 Core 返回 `incompatible`（退出码 8），提示需要支持该能力的 Cloud/新版 Core，不猜测旧路由。已有命令继续使用兼容 v4.11.8 的原路由，包括 `monitoring embedding-calls`、`mcp-server resource-templates` 和使用 `--file` 的市场安装。

```sh
lbctl op list --domain agent --search run
lbctl op describe agent.create
lbctl op call agent.list -o json
printf '%s' '{"agent_data":{"name":"demo","config":{}}}' | lbctl agent create --file - --yes
lbctl agent runs list <agent-uuid>
lbctl monitoring executions --file filters.json
lbctl op stream <streaming-operation-id> --file input.json --yes
lbctl agent debug <agent-uuid> --file debug.json --yes
lbctl agent debug <agent-uuid> --message '你好' --yes
lbctl agent debug <agent-uuid> --message '请概括附件' --attach ./report.pdf --attach ./image.png --yes
```

重复使用 `--attach` 可上传多个本地文件，上传与调试使用同一调用者身份。它也可与 `--file` 合用，将上传 ID 合并到 `payload.artifact_ids`。每个本地文件最多 10 MiB，总计最多 20 个不同引用。上传失败时不启动调试，超时后不自动重跑，调试事件逐条流式输出。调试普通 Agent 时，Core 会把授权的附件引用交给 Runner，具体如何读取由 Runner 和模型决定。命令处理器只使用文本，调试时请省略 `--attach`。

命令处理器报告运行失败时，`agent debug` 以退出码 10 结束。Core 提供运行 ID 时，最终回执会包含该 ID。

`agent debug --message` 将文本作为 `payload.text` 发送。`--message` 和 `--file` 选择其中一项。

用 `lbctl agent runs watch <agent-uuid> <run-id>` 跟踪已有运行。每条事件都带序号，中断后用 `--after-sequence <最后输出的序号>` 续看。可用 `--timeout 5m` 设置本次跟踪总时长。

Codex 设备登录和 Assistant 会话使用已保存的成员身份。

```bash
lbctl provider codex login <provider-uuid> --yes
lbctl assistant chat --message '列出我的机器人' --yes -o json
lbctl assistant chat <会话ID> -o json
lbctl assistant chat <会话ID> --choose bot=new --choose model=model-2 --revision 1 --yes
lbctl assistant chat <会话ID> --approve --revision 1 --yes
```

设备登录先显示授权网址与设备代码，再轮询授权结果。`--wait-timeout` 可限制等待时长。在终端运行 `lbctl assistant chat` 可连续输入消息，并逐批审阅工具调用。脚本先读出待审批内容，再携带该修订号，通过 `--approve` 或 `--reject` 提交决定。断线后用会话 ID 查看执行进度。

工作区助手返回 `status: choice` 时，从 `choice_plan.fields` 查看字段键和选项 ID。每个字段传一个 `--choose`，并指定该方案的修订号。如果下一轮提出写操作，再根据新的修订号审阅并确认。

要切换一条已有 Bot 路由，先用 `lbctl bot get <bot-uuid>` 找到绑定 ID。执行 `lbctl bot routes bind <bot-uuid> --binding <id> --agent <agent-uuid> --dry-run` 预览，再用 `--yes` 应用。绑定到聊天时使用 `--pipeline`，绑定到工作流时使用 `--workflow`。此命令要求 Core 提供 `bot.routes.bind` 操作。

`op call` 的 `--file path|-` 可选，接受 JSON/YAML 对象，默认 `{}`；`op stream` 必须提供 `--file`。通用调用从 `op describe` 获取风险与执行模式；目录隐藏但 CLI 已登记的 ID 使用内置契约，未知隐藏 ID 仍不可调用。write/high/dangerous 操作交互时确认，非交互时必须 `--yes`。友好命令使用登记的操作契约并遵循相同确认规则。请求体、API Key 和确认答案不能同时读取 stdin。SSE 每收到事件即按选定格式输出，最后输出完成结果；错误或未收到 `done` 就断开连接会失败，不自动重试。

位置参数自动填入同名 Core 字段，其余字段通过 `--file` 提供。请求体是**操作输入对象**，不是旧 HTTP 接口的请求体：创建 Agent 使用 `{"agent_data":{...}}`，调试使用 `{"payload":{...}}`，`monitoring execution <id>` 需要 `{"source":"agent"}` 或相应执行来源。位置参数与文件内 ID 冲突时本地拒绝。`--help` 列出输入字段名，目录可见的操作可用 `op describe` 查看完整 schema。所有命令支持简洁输出和 `-o json|yaml`，全部 Core 请求携带规范命令路径的 `X-LangBot-Client-Command`。

### 命令总表

`lbctl schema --summary` 提供完整离线索引；`lbctl schema --command "agent create"` 查看参数和安全要求，各命令组的 `--help` 显示位置参数。

| 命令组 | 子命令 |
| --- | --- |
| 连接和部署 | `context`、`whoami`、`capabilities`、`status`、`doctor`、`version`、`install`、`adopt`、`start`、`stop`、`restart`、`upgrade`、`uninstall`、`logs` |
| 通用操作 | `op list/describe/call/stream` |
| Agent | `list/get/create/update/delete/metadata`、`runs list/events`、`debug`（流式） |
| Workflow | `workflow list/get/options/create/update/copy/delete/test`, `workflow executions list/get`, `workflow versions list/get/restore`, `workflow table list/get/create/update/delete`, `workflow table rows list/add/update/delete` |
| Schedule | `schedule list/get/preview/create/update/pause/resume/trigger/archive/delete`, `schedule runs`, `schedule runs cancel` |
| Plugin | 原有 list/get/config/logs/delete/upgrade；`permissions get/confirm`、`search`、`readme`、`debug-info`、`config-file upload/delete`、`github releases/assets`、`page-action`、`install local/github/marketplace` |
| Bot | 原有 CRUD；`routes preview/status`、`message send/test`、`logs`、`runtime`、`admins list/add/delete`、`group-filter preview/apply`、`setup <platform> start/status/cancel` |
| Monitoring | 原有 messages/llm-calls/tool-calls/embedding-calls/sessions/errors/message/session；`overview`、`executions`、`execution`、`tokens`、`inflight`、`feedback list/stats`、`export <kind>`、`session analysis/reset` |
| 聊天 | 原有 CRUD/copy/apply/extensions/run；`metadata`、`defaults`、`chat history/reset/connections/broadcast`、`migration preview/execute` |
| Model | `list/get/create/update/delete/test --type llm\|embedding\|rerank\|asr\|tts`、`default get`、`starred get/set` |
| Provider | 原有 CRUD/scan-models；`models count`、`codex start/poll/status/cancel/disconnect` |
| Skill | 原有 CRUD/files/preview/install；`directory scan/import`、`reload`、`package get`、`github preview`、`zip preview` |
| MCP server | 原有 CRUD/resources/resource-templates/logs/test；`runtime` |
| Knowledge | 原有 knowledge-base/engine/parser 命令；`knowledge-base migration preview/execute` |
| 能力发现 | `adapter list/get`、`requester list/get`、`tool list/get`、`extension list`、`stats` |
| API key/Webhook | `api-key list/get/create/update/delete`、`webhook list/get/create/update/delete` |
| Settings | `governance get/update`、`operation-logs list/filters/export` |
| Workspace | `current/get`、`language get/update`、`member list/update/remove`、`invitation create/list/revoke` |
| Assistant | `list/get/create/turn/run/stream/stop` |
| File | `file image upload/get` |
| System | `storage-analysis`、`model-availability`、`model-recommended`、`plugin-status` |
| 其他原有命令 | `task`、`sandbox`、`api`、`raw`、`schema`、`completion` |

Bot setup 平台：`dingtalk`、`lark`、`qqofficial`、`slack`、`wecombot`、`weixin`，二维码/授权信息以文本输出。导出类型：`messages`、`sessions`、`errors`、`llm-calls`、`embedding-calls`、`feedback`。`assistant run` 调用 `assistant.run.start`，`assistant stream` 使用 SSE。操作已保存的 ASR/TTS 模型时，CLI 会探测模型列表路由。测试草稿时，如果 Core 的能力目录缺少该项，CLI 会用 `OPTIONS` 探测测试路由。不指定类型的 `model list` 保持原有三类聚合。

### 插件安装与权限确认

```sh
lbctl plugin install marketplace <author> <name> --version 1.2.3 --wait
lbctl plugin install local --file plugin.lbpkg --confirm-permissions
lbctl plugin install github --file github.json --confirm-permissions
lbctl plugin permissions get <author> <name>
lbctl plugin permissions confirm <author> <name> --yes
lbctl plugin permissions confirm <author> <name> --capability storage.plugin --operation agent.list --yes
```

`plugin permissions get` 返回待确认状态时，默认、JSON 和 YAML 输出会包含可选的 WebUI 扩展页面地址和目标 Workspace。可使用有权管理插件的账户在该页面审阅权限，也可使用 `plugin permissions confirm`。审批后再次运行命令核对状态。

默认确认全部声明权限，也可逐项指定；compat 模式始终提交完整权限集合。Core 按 API Key 自身权限逐项校验，不能提权。`--confirm-permissions` 隐含等待安装成功、确认权限并核验启用状态，需要 `plugin.permissions.confirm_api_key` 和 `operation.invoke`；安装失败不继续确认。本地和 GitHub 安装从包内 manifest 确定插件身份，不把文件名或仓库名当作插件名；GitHub 确认会下载选定的公开 release asset 检查 manifest，不向 GitHub 发送 Workspace Key。

### Core 权限边界

操作目录按权限、principal 和 exposure 过滤，不等于全部友好命令。目录隐藏但 CLI 已登记的操作可使用固定契约调用，最终权限仍由 Core 校验。Workspace 成员/邀请、provider codex、Assistant、聊天 迁移、知识库迁移自动使用成员会话，等价的 `op call/describe/stream` ID 同样适用。其他命令即使已配置成员 token 也默认使用 API Key；显式传入 `--as-member` 才改用成员会话。知识库迁移 `preview` 对应 `/api/v1/knowledge/migration/status`。

### 接收新创建的 API Key

Core 只在创建时返回一次新密钥。如需签发只读密钥，可将 `{"name":"ci-reader","scopes":["resource.view"]}` 写入 `key.json`，使用拥有 `api_key.manage` 权限的身份执行以下 Shell 命令。

```sh
LANGBOT_CI_KEY=$(lbctl api-key create --file key.json --key-stdout --yes) || exit 1
```

命令向标准输出写入新密钥和一个换行。原先读取 JSON `.data.key` 的脚本应改用上述写法。普通终端、JSON 和 YAML 输出均会遮蔽密钥，`op call api_key.create` 同样适用。创建请求中断后，可先用 `lbctl api-key list` 核实是否已经创建。

### Workspace 邀请

使用 `lbctl auth login` 登录对当前 Workspace 具备 `member.invite` 权限的成员账户。在 `invite.json` 中填写受邀邮箱和角色，例如 `{"email":"teammate@example.invalid","role":"viewer"}`。

```sh
lbctl workspace invitation create --file invite.json --yes
lbctl workspace invitation list
```

回执显示 Core 是否已发送邮件。未配置邮件服务或投递失败时，如果标准输入和输出均为终端，CLI 会显示一次链接，方便私下交给受邀人。JSON、YAML、管道、重定向输出和 `op call workspace.invitation.create` 都会遮蔽令牌和链接。

脚本如需接收链接，请在创建邀请时捕获。原先读取 `.data.link` 的脚本可直接把标准输出存入变量。

```sh
INVITE_LINK=$(lbctl workspace invitation create --file invite.json --link-stdout --yes) || exit 1
```

标准输出只写一行 URL，错误写入标准错误。请求中断后，先查看邀请列表再决定是否重发。为同一邮箱再次发出邀请会撤销先前待接受的链接。

### 成员会话

```bash
lbctl auth login --email you@example.com
lbctl auth login --email you@example.com --password-stdin < password-file
lbctl auth login --email you@example.com --totp
lbctl auth set-token --stdin < token-file
lbctl workspace member list
lbctl op list --as-member
lbctl auth logout
```

如果你的成员账号能访问多个工作区，可以先在目标 Core 上列出它们的名称和 ID，再将所选 ID 绑定到已保存的 context。以下示例使用名为 `team` 的 context。

```bash
lbctl --context team auth login --email you@example.com
lbctl --context team workspace list
lbctl context update team --expect-workspace <uuid>
lbctl --context team --as-member whoami
```

把 `<uuid>` 换成目标工作区的 ID。同名的工作区按 ID 区分。即使 context 同时配置了 API Key，列举工作区也会使用成员会话。绑定后，后续成员命令会使用所选工作区。最后一步 `whoami` 核对 Core 返回的身份。API Key 使用 Core 为该 Key 绑定的工作区。

首次登录会保存 URL：`lbctl auth login --endpoint http://<主机>:5300 --email you@example.com`。context 没有配置 API Key 时，后续命令直接使用该登录。账号只有一个 Workspace 时自动选中，有多个时按上例选定一次。密码、TOTP/恢复码均隐藏输入；`--totp` 完成 Core 返回的 challenge，密码来自 stdin 时仍需可用的控制终端输入验证码。成员 token 保存到当前 context 配置文件的可选 `user_token` 字段，凭据配置原子写入且权限为 `0600`；API Key 仍只保存环境变量引用。`LANGBOT_USER_TOKEN` 优先于保存的 token。输出会打码；不要将密码或 token 放入命令行参数。

Cloud 禁用密码登录，返回 `password_login_disabled`。先登录目标 Workspace 的 WebUI，在浏览器开发者工具 → Application/Storage → 对应域名的 Local Storage 中复制 `token`，粘贴到 `lbctl auth set-token --stdin` 并以 EOF 结束，或通过受保护的 stdin 管道传入。token 等同密码，不要放进日志或截图。CLI 不自动续期：过期或成员请求被 Core 返回 401/403 时统一报 `requires_member_session`（退出码 3），需重新登录或导入新的 WebUI token；缺少 token 时发请求之前即报错。`auth logout` 清除保存的 token；若使用环境变量还需 `unset LANGBOT_USER_TOKEN`，它不会撤销其他浏览器会话。成员操作通过 `/api/v1/workspaces/current` 核验权限和 Workspace 绑定，不使用仅允许 API Key 的 system 身份探测接口。

### 上传 Artifact

上传一份本地文件（最大 10 MiB），可以在多个 Agent 调试会话或知识库中复用。结果包含 Artifact 的 `id` 和 Core 返回的到期时间。将该 ID 传给其他命令时，请使用相同的 Workspace 和身份。

```sh
lbctl artifact upload --file ./guide.pdf --yes
```

### 按显式清单交付 Artifact

创建 JSON/YAML 清单，填写 Core 返回的 ID，也可指定本地文件名。

```yaml
artifacts:
  - id: art_0123456789abcdef0123456789abcdef
    name: report.pdf
  - id: art_fedcba9876543210fedcba9876543210
```

```sh
lbctl artifact collect --manifest outputs.yaml --dir ./delivery
lbctl --as-member artifact collect --manifest outputs.yaml --dir ./delivery
```

`--manifest -` 读取标准输入。默认文件名为 `ID.bin`，不安全的名称使用 ID 的 SHA-256 生成。显式名称须为最多 255 字节的可移植单个文件名，路径、设备名和尾部空格/点会在本地校验时拒绝。文件名按忽略大小写校验唯一性。同一 ID 与文件名重复时只获取一次，并记录出现次数。同一 ID 指向不同文件名时，会在网络访问前返回输入错误。

收取使用 `resource.view` 权限，每个 ID 的元数据与内容请求使用同一份 API Key 或成员身份快照，并分别由 Core 授权。服务端名称保留为元数据，本地输出路径由清单决定。下载遵循 Core 的 10 MiB 限额，按元数据大小与 SHA-256 校验二进制和空内容。校验通过的临时文件通过输出目录内的无覆盖硬链接原子发布，因此文件系统需要支持硬链接。已有同内容文件仍会重新授权、下载和校验。已有异内容文件返回 `artifact_destination_conflict`。

Human 和 JSON/YAML 报告保留逐项 ID、目标、阶段、预期大小/摘要、实际接收字节数/摘要和结构化错误。失败条目会保留已完成文件，HTTP 400/403/404/410、超限和传输中断证据保存在逐项结果中。取消会保留已完成和未开始记录。部分失败时退出码非零。

### 二进制文件

上传继续使用已有 multipart 路由。`file image get <key> -O image.png` 从 `/api/v1/files/image/<key>` 下载原始字节，不依赖 `operation.invoke`，Core v4.11.8 也可使用。不传 `-O` 时仅允许向非终端 stdout 写入二进制；成功时不输出 JSON envelope。将图片重定向到 stdout 时，错误写入 stderr。收到 HTML 或 JSON 响应时保留原有输出文件。

Core 支持 `operation.binary_base64` 后，`op call file.image.get --file request.json` 原样保留 JSON 中的 base64 字段（`output_schema` 标注 `contentEncoding: base64`）。加上 `--decode-binary content -O image.png` 可将指定顶层字段解码到文件，两项参数必须同时提供。system wizard 属于 WebUI 引导进度，不是无界面资源管理操作，因此不提供对应命令。
