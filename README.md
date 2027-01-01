<div align="center">

<a href="https://langbot.app">
<img src="https://raw.githubusercontent.com/langbot-app/LangBot/master/res/logo-blue.png" width="96" alt="LangBot"/>
</a>

<h1>LangBot CLI</h1>

<p>Control your LangBot Workspace and self-hosted deployments from the terminal.</p>

English / [简体中文](README_CN.md) / [繁體中文](README_TW.md) / [日本語](README_JP.md) / [Español](README_ES.md) / [Français](README_FR.md) / [한국어](README_KO.md) / [Русский](README_RU.md) / [Tiếng Việt](README_VI.md)

[![Release](https://img.shields.io/github/v/release/langbot-app/langbot-cli)](https://github.com/langbot-app/langbot-cli/releases/latest)
[![CLI checks](https://img.shields.io/github/actions/workflow/status/langbot-app/langbot-cli/ci.yml?branch=main&label=checks)](https://github.com/langbot-app/langbot-cli/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/github/license/langbot-app/langbot-cli)](LICENSE)

<a href="https://langbot.app">Website</a> ｜
<a href="https://github.com/langbot-app/LangBot">LangBot Core</a> ｜
<a href="https://github.com/langbot-app/langbot-cli/releases">Releases</a> ｜
<a href="https://github.com/langbot-app/langbot-cli/issues">Issues</a>

</div>

<p align="center">
<a href="#installation">Install</a> ·
<a href="#connection">Connect</a> ·
<a href="#deployment">Deploy</a> ·
<a href="#resources">Resources</a> ·
<a href="#automation">Automation</a> ·
<a href="#source">Build</a>
</p>

---

Output language is detected automatically (English or Simplified Chinese).
Override it with `--lang en`, `--lang zh-Hans`, or `LBCTL_LANG`. Use `--verbose`
for full installation subprocess output. The first run prints the terms and
anonymous telemetry notice to stderr; disable telemetry with
`LANGBOT_TELEMETRY=0` or `DO_NOT_TRACK=1`. JSON/YAML and schema output remain
language-independent. See [output and localization](dev-docs/localization.md).

The standalone LangBot command-line tool, provided as `lbctl`. It manages Workspace resources over HTTP, with multiple contexts, identity and capability discovery, resource management, RAG configuration discovery, Chat extensions and test runs, runtime records and Sandbox diagnostics, asynchronous task waiting, and installation, adoption, lifecycle management, and upgrades for native Python and Docker Compose deployments.

Use a LangBot Core that provides:

- API Key authentication for `/api/v1/system/context` and `/api/v1/system/capabilities`.
- Bot, Chat, Knowledge Base, Provider, Model, Plugin, Skill, MCP Server, and task APIs.
- Server-side redaction through `include_secret=false` for Provider/Model queries.

`lbctl` executes operations according to the capabilities, Workspace bindings, and permissions declared by Core.

<a id="installation"></a>

## Installation

macOS, Linux, or Windows Git Bash:

```sh
curl -fsSL https://download.langbot.app/install.sh | sh
```

Windows PowerShell:

```powershell
irm https://download.langbot.app/install.ps1 | iex
```

The installer selects the binary for your platform and verifies SHA-256. The shell installer defaults to `~/.local/bin`; the PowerShell installer defaults to `%LOCALAPPDATA%\Programs\lbctl` and adds it to your user `PATH`.

Cloudflare Workers serves the download mirror for installers, binaries, and checksums. Releases are synchronized from [GitHub Releases](https://github.com/langbot-app/langbot-cli/releases), where the original files are also available. Set `LBCTL_VERSION` to install a specific published version.

<a id="source"></a>

## Build from source

```sh
make build
./bin/lbctl version
./bin/lbctl --help
```

The Go baseline is 1.26. Run the compiled binary directly; deployment management supports native Python and Docker Compose.

<a id="connection"></a>

## Configure remote instances

Local installations connect automatically: `lbctl install` creates a per-instance API key and a `local-…` context, so `lbctl whoami`, `lbctl bot list`, and `lbctl model list` work without WebUI setup. After startup, the authenticated Workspace is bound to the context so resource writes retain the usual permission and identity checks. The first context becomes current; use `lbctl context use <name>` to switch between instances. Active contexts, including Cloud connections, keep their selection and explicit credential settings. When a new local instance replaces an uninstalled one at the same endpoint, the new context becomes current without changing the retired context's key.

For remote services, provide the API Key through an environment variable or one-time stdin input. Configuration is selected in this order: `--config`, `LANGBOT_CONFIG`, then `~/.config/langbot/config.yaml`. It stores a credential reference rather than the key itself. `context list`, `context show`, `status`, and `doctor` display the selected configuration path. Without a name, `context show` inspects the current context. Offline credential availability does not verify authentication; use `context check` or `whoami`.

Automatic local authentication requires Core **v4.10.11+**, which supports both `api.global_api_key` and `/api/v1/system/context` for Workspace binding. Earlier versions skip automatic authentication without affecting installation or lifecycle operations. Keys use 32 cryptographically random bytes and are stored in Core's `data/config.yaml` and a separate owner-only `.api-key` file in the deployment directory (0600 on Unix; the user's directory ACL on Windows). The lbctl config stores only a `local_deployment` file reference. Existing nonempty global keys are reused. `start`, `restart`, and `upgrade` configure older installations when starting them; repeated installation also repairs authentication. `adopt` never restarts services: when it adds a key, run `lbctl restart` as prompted. Docker-owned configuration is accessed through a short-lived container without host sudo; adopted Compose files remain unchanged.

Automatic connection is best-effort: a credential configuration or Workspace binding failure produces a warning (`local_auth_error` in JSON/YAML), without changing the deployment operation's outcome. Correct the local API configuration and run the instance-specific restart command in the warning to retry. Normal service health and upgrade backup checks still apply.

To intentionally reveal the selected key for an MCP client or another local tool, run `lbctl auth show-key --yes`. This prints the raw key; do not share or capture it in public logs. Ordinary commands redact it. After manually rotating Core's key, restart with lbctl to refresh the local credential.

For remote services, create a Workspace API Key in the target LangBot dashboard's API Key management after initial setup. Authenticated commands detect missing credentials and show the selected environment variable, hidden-input PowerShell/Bash examples, and a same-target `whoami` verification step. JSON/YAML includes `error.reason` and `error.guidance`; the error type remains `auth` with exit code 3. A rejected key is reported separately from an unset variable; the CLI never prompts automatically for a remote key.

First discover the Workspace associated with the key:

```sh
export LANGBOT_PRODUCTION_API_KEY='<api-key>'

LANGBOT_API_KEY="$LANGBOT_PRODUCTION_API_KEY" \
  lbctl --endpoint https://bot.example.com/langbot whoami
```

Save the target once. The Workspace is selected from the key on the first write and remembered:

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

Manage multiple targets:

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

Connection settings follow this precedence, with validation of the selected target and credentials.

| Setting | Precedence |
|---|---|
| Context | `--context` → `LANGBOT_CONTEXT` → current context |
| Endpoint | `--endpoint` → `LANGBOT_ENDPOINT` → context configuration |
| Key | `--api-key-stdin` → `LANGBOT_API_KEY` → context credential (`--api-key-env` reference or automatic local deployment) |
| Timeout | `--timeout` → `LANGBOT_TIMEOUT` → context configuration → 30s |

Use `--api-key-stdin` for a single invocation and `--file -` separately for request-body input. `--endpoint` together with `LANGBOT_API_KEY` or `--api-key-stdin` also works for one-off reads and writes; a key saved for another URL is never reused. Without a selection, lbctl uses the only saved context or the only installed local instance. If a saved context later receives a key for another Workspace, the command stops with `target_mismatch`.

Credential stdin must be closed after the key is provided. Its wait budget uses the resolved `--timeout` / `LANGBOT_TIMEOUT` / context timeout (30s by default), separately from each HTTP request; a timeout returns `network` with `reason: stdin_timeout` and exit code 7 without sending an authenticated request.

## Run a Coding Agent on this machine

Use an lbctl Runtime for new Coding Agents. The plugin SDK path for launching local coding tools through `CodexAgent`, `ClaudeCodeAgent` and `ACPAgentRunner` is **deprecated** and will receive no new features. Existing plugin bindings, including SSH and daemon configurations, continue to work without pairing. Connecting a Runtime leaves those bindings unchanged. To try it alongside a plugin, create a separate Agent and select a program on the connected machine.

### Connect an execution machine

With a compatible Core, open the Runtimes page and copy the setup command. If lbctl is already installed, run this on the machine that will execute programs.

```sh
lbctl setup --endpoint https://core.example
```

Otherwise, these installers download and verify lbctl and start setup. Use a release that includes the setup command.

```sh
curl -fsSL https://raw.githubusercontent.com/langbot-app/langbot-cli/main/install.sh | sh -s -- --setup --endpoint https://core.example
```

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/langbot-app/langbot-cli/main/install.ps1))) --setup --endpoint https://core.example
```

Sign in, match the terminal code and connect the machine. Use `--no-browser` over SSH to open the private link on another device. The CLI only needs an outbound connection.

Setup discovers supported programs, including tools installed later. On Linux and macOS with Node.js 22+ and npm, it prepares missing Codex and Claude Code adapters in your private profile. Windows requires native ACP executables. Programs run as your OS user. Use `lbctl runtime revoke codex --profile default --yes` to exclude Codex from automatic discovery. Explicit trust restores access.

By default lbctl attempts to start the Runtime at user login through systemd, launchd or Windows Task Scheduler. If the service manager is unavailable, keep the terminal open. Use `--foreground` to skip registration, `--name` for a display name or `--profile` for another local connection. Use `lbctl runtime paired` to review the profile. Revoke the machine in Core and run `lbctl runtime unpair --yes` to remove the local service and credential. Supply the same `--profile` if you chose one.

The Agent settings show the model and reasoning level the program reports for a new session. Missing values appear as **Unable to read**. Refreshing preserves manual selections. Choose **Clear override** to use the program’s setting again. Each pairing profile has its own `runtime-home` under `LANGBOT_HOME/paired/<profile>`. To offer Codex providers, configure the local `[model_providers.<id>]` entries in `runtime-home/.codex/config.toml`. OpenCode supplies provider names through its model catalog. Provider credentials stay local.

### Native All-in-One

When Core and your Coding Agent run on the same machine, an instance installed with `lbctl install --driver native` supervises its own `local` Runtime. Install the ACP program locally. You do not need a LangBot Runner plugin. With a compatible Core and lbctl, run these commands as the owner of the instance.

```sh
lbctl runtime local -o json
lbctl runtime trust opencode
lbctl runtime trust opencode --yes
```

The first command looks for supported programs on your PATH without starting them. For Antigravity, install a version of `agy` that supports `agy acp` and use `antigravity` as the program ID. Check the path and arguments in the preview before approving. The instance remembers the resolved executable and the exact launch spec. The WebUI shows detected programs before approval. Only approved, available programs can run. Select `runtime:local/opencode` in the Agent or Chat pipeline. Use `--name` or `--dir` to target another native instance.

The supervisor connects to the instance's loopback port with its existing local API key and stops with Core. No separate daemon or key entry is needed. The Agent runs under the service account and gets a separate home at `runtime-home` in the instance directory. Configure the provider there if needed. Keep that account and directory private. The child receives only a short-lived run credential from LangBot.

Use `lbctl runtime revoke opencode --yes` to remove access. Changing the approved set reconnects the local node and interrupts its active runs. Finish pending work first. A CLI upgrade may require one instance restart to load the new supervisor. For a signed catalog or custom spec, follow the explicit policy steps below.

### Pair another machine from the WebUI

In the Workspace's Runtimes page, add a machine and copy the one-time command. Run it as the machine owner with a compatible lbctl. Check the Core HTTPS address first. The code is sensitive until used or expired.

```sh
lbctl runtime pair --endpoint https://core.example --code ONE_TIME_CODE
```

The command searches the local PATH without starting programs. Review the paths and arguments, then type the IDs to approve, separated by commas. Press Enter to pair without granting execution. A machine with no approved programs still appears in the WebUI. Codex requires `codex-acp` and Claude Code requires `claude-agent-acp`. The machine reports program IDs and availability, keeping executable paths and the device credential local. Select an available program on that machine when creating an Agent. Messages and scheduled events still reach the same Agent.

Keep the command running in the foreground. Ctrl+C disconnects without forgetting the profile. Use a second terminal under the same account to review and change approvals. Finish active work first because changes to approvals or detected programs reconnect the machine and interrupt active runs.

```sh
lbctl runtime paired -o json
lbctl runtime trust codex --profile default
lbctl runtime trust codex --profile default --yes
lbctl runtime revoke codex --profile default --yes
lbctl runtime connect
```

Use `--profile NAME` on all commands for additional connections. On `trust` and `revoke`, omitting `--profile` selects the native instance. The private directory under the lbctl home is `paired/NAME`. It holds `connection.json`, the session files, the workspace and `runtime-home` for provider configuration. Programs run with the owner's OS permissions. Use a separate account for untrusted work.

For automation, use `--code-stdin` instead of `--code` and close stdin after writing the code. This keeps it out of shell history and process arguments. Noninteractive pairing grants no execution unless you explicitly specify, for example, `--approve codex,opencode`. If the exchange is interrupted, check the device in Core before requesting a new code. To remove access, revoke the device in the WebUI, then run `lbctl runtime unpair --yes` locally. This deletes the local connection and approvals, retaining files and provider settings.


### Separate execution machine or explicit policy

Use a Core build with the runtime gateway. The execution machine opens the connection to Core. Only loopback endpoints may use HTTP. A reverse proxy must support WebSocket upgrades at `/api/v1/runtimes/ws` and binary HTTP requests at `/api/v1/runtimes/runs/`.

Install the agent locally. Create a private working directory and put a local `policy.json` outside it. For OpenCode, replace these paths with existing absolute paths on your machine.

```json
{"root":"/srv/langbot-projects","executables":{"opencode":"/opt/bin/opencode"}}
```

Inspect the launch arguments and executable before saving trust. Pipe the Workspace API key from your secret store or redirect an owner-only file as below. Never include the key on the command line. Select the connected `runtime:desk/opencode` runner in Core.

```sh
lbctl runtime trust opencode --policy policy.json -o json
lbctl runtime trust opencode --policy policy.json --yes
lbctl runtime --runtime-id desk --policy policy.json --endpoint https://core.example --api-key-stdin < /private/workspace.key
```

Use `--workspace UUID` to pin the Workspace or `--once` to exit after one run. Restart the daemon after editing its policy. Disconnection cancels local tasks. The daemon reconnects without replaying the previous work. The working directory and session state are scoped to the Core, Workspace, agent and conversation. By default the isolated agent home and ACP state live under `.lbctl-sessions` next to the policy. Override `session_dir` or supply a separate `agent_home` with the agent's login. Keep both private. The execution process has its local OS account's permissions. Use a dedicated account or sandbox when isolation matters.

Each connection accepts up to eight runs, including queued requests. Turns in a session run in arrival order. Different sessions can run concurrently. Queued runs remain cancellable and keep their original deadlines.

Built-in ACP profiles map `codex` to `codex-acp`, `claude-code` to `claude-agent-acp`, `opencode` to `opencode acp`, `gemini` to `gemini --acp`, `kimi` to `kimi acp`, and `antigravity` to `agy acp`. In `executables`, map each command name (for example, `agy`) to the absolute path of its executable. Pass `--spec manifest.json` to inspect a custom manifest. A minimal example is `{"id":"example","protocol":"acp-v1","command":"example","args":[]}`. A changed unsigned spec requires fresh approval. For signed profiles, configure `public_keys` by key ID with base64 Ed25519 public keys and advertise additional IDs in `harnesses`. Signature verification covers the compact UTF-8 JSON fields in the order shown. Only local `local_mcp` entries can start stdio servers. Core may supply HTTP or SSE MCP descriptors. The optional `line-v1` protocol handles text only. Verify a signed declaration with `lbctl runtime trust ID --spec ID.json --policy policy.json`. Confirming it with `--yes` replaces any unsigned pin for that ID. Obtain publisher keys independently from a trusted release channel.

Signed profiles trust the publishers listed in the machine policy. Use a separate policy per trust domain. For a private CA on Linux, set `SSL_CERT_FILE` or `SSL_CERT_DIR` to an absolute path containing only public certificates. These paths are passed to child processes. Agents that filter the environment must allow them for nested `lbctl run` calls. On macOS and Windows, configure the system trust store.

An untrusted manifest fails before attachments or a child process are created. An invalid signature cannot fall back to an unsigned approval. A nonzero child exit, ACP error or expired run fails that run. The daemon accepts subsequent work. In `--once` mode an unsuccessful run exits nonzero.

### Commands inside a run

The child receives a short-lived token and a local `SKILL.md`. With run markers present, lbctl exposes only run operations, their schema and help. The child never needs a Workspace key. Core authorizes each request. Run `lbctl run resources list -o json` to see the current grants. Use `tool describe` or `workspace describe` for the input schema of a selected operation before calling it.

Files are relative to `LBCTL_RUN_DIR`. Initial attachments arrive automatically in a disposable inbox by default. Enable `on-demand-inputs` on the Agent or Chat Runner to defer downloads. This requires a runtime advertising `input_on_demand`. With this setting, the prompt lists each attachment's `ref`, metadata and a generated `dest`. Pass the selected reference and destination as literal arguments to `lbctl run input read REF --dest DEST`. Unselected files stay on the source side. Keep project output outside the inbox. Skill downloads verify the ordered `sha256-tree-v1` manifest and expose a read-only tree in that same inbox. The daemon removes the inbox on completion, failure or cancellation. Copies made by the agent and files exported elsewhere remain under local control.

```sh
lbctl run resources list
lbctl run history list --json '{"limit":10}'
lbctl run knowledge list
lbctl run knowledge search --json '{"kb_id":"KB","query":"question","top_k":5}'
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

For a truncated tool or Workspace response, check `data.result_ref`. Use it during the same run to fetch the original JSON. Append each page's `data.text` in order, following `data.next_offset` until it is null. Offsets and limits count characters. The default page size is 8192 and the maximum is 16384. If no reference is returned, check `data.reason` and the bounded preview. Never repeat an action to recover the rest of its response.

An upload registers a temporary output. Use the returned `data.file.id` as `FILE_ID` for the requested action.

| Grant in `run resources list` | Action |
| --- | --- |
| `output_reply` | `lbctl run reply files FILE_ID` sends files to the original conversation. A `queued` receipt waits for the completed pipeline message. |
| `output_commit` | `lbctl run output commit FILE_ID` publishes the selected output only when explicitly requested, including private tasks without chat delivery. Core fixes the recipient and rechecks authorization. |

Reply and publication are independent. If neither is granted, return a text response without uploading files.

A direct reply with `error.type=result_unknown` and `error.server_code=file_delivery_unconfirmed` (exit 7) may have reached the platform. Check the original conversation. Do not resend automatically.

Only edit documents with explicit authorization. Read the current version first. The old text must occur exactly once. A successful edit publishes the change and reindexes the file. Read the file again after a conflict. Search accepts `top_k` from 1 to 100. Choose one `document_id` or `chunk_id` per read.

Use `--json -` to read a JSON object on stdin. Uploads are limited to 10 MiB per file. Reuse the same upload ID only with identical name, MIME type and bytes. Check the original conversation before retrying an uncertain delivery.

<a id="deployment"></a>

## Local deployment and upgrades

Install the latest stable Core with an isolated, automatically provisioned Python 3.12 runtime:

```sh
lbctl install
lbctl install --driver native --name mybot --port 5301 --yes
lbctl install --driver docker --name container --port 5302
lbctl upgrade --yes
lbctl update --check
lbctl update
```

Native is the default, including non-interactive installs. On a terminal, when Docker Compose v2 and its daemon are available, the wizard offers native (recommended) or Docker. Enter selects native; `--yes` skips prompts. An occupied HTTP port offers the next free port. Prompts follow `LANG`. Pin Core with `--version vX.Y.Z`; `upgrade` requires `--yes` and otherwise resolves the latest stable version from LangBot Space, with GitHub as fallback. `update` (alias `self-update`) upgrades **lbctl**, not Core; package-managed installations print the package manager command instead.

New instances use `$LANGBOT_HOME/instances/<name>` (`--name default`). `LANGBOT_HOME` defaults to `~/.langbot`, `/opt/langbot` for root, or `%LOCALAPPDATA%\LangBot` on Windows. Existing locator registrations, including `~/.config/langbot/deployment`, remain manageable. Native installs use checksum-verified uv 0.9.11 under `tools/uv/0.9.11`, managed Python under `tools/python`, and a separate `venvs/vX.Y.Z` for each Core version; system uv and Python are not used or modified. Optional dependencies: `--extra seekdb,milvus,valkey`.

Native services use systemd (user units for non-root), launchd LaunchAgents, or Windows per-user login startup (`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`), with a pidfile-backed process fallback where these managers are unavailable. Windows installs do not require administrator privileges: `windows-run` starts a detached supervisor immediately and registers it for the current user's next login. `stop` removes the startup entry; `start` restores it, and `uninstall` removes it. Existing scheduled-task deployments keep their recorded manager. The Windows startup command must fit the registry Run key's 260-character limit; use shorter binary and deployment paths if installation reports that limit. For systemd user units, run `loginctl enable-linger` to retain the service after logout. Runtime logs are stored in `instances/<name>/logs/langbot.log` with three rotated files and a 10 MiB limit per file. Installation output is saved to `logs/install.log`; installation failures report the failed step, existing log paths, and applicable recovery commands. `start`, `stop`, `restart`, `status`, `logs -f`, `doctor`, `upgrade`, and `uninstall` select the recorded driver. `doctor` reports missing Box sandbox, stdio MCP, and audio capabilities (Docker/Podman/nsjail, node+npx, and ffmpeg respectively).

Rerun `lbctl install` with the same name and port to repair a failed native installation. Without `--version`, an existing native deployment retains its recorded Core version, identity, and data while missing runtime dependencies and service registration are repaired. Use `lbctl upgrade --yes` to change Core versions. Registration conflicts identify the existing deployment and print a command to resume that instance instead.

Use `--name <instance>` or `--dir <directory>` with `start`, `stop`, `restart`, `uninstall`, and `autostart` to select a local instance independently of the current context. Do not combine these local selectors with connection flags. A successful native uninstall preserves its record and data but releases its endpoint registration, allowing another name or directory to reuse that port.

Native upgrades prepare a new venv before stopping the service, back up data while excluding rebuildable caches/venvs, and check `/healthz` after switching. A failed health check restores the previous version and data. The newest three backups are retained. Uninstall preserves data and backups unless `--purge-data` is explicitly passed.

On Windows, the supervisor releases its console before acquiring the instance lock or starting Python. Login startup can briefly flash a console, but leaves no persistent console window. Python and process-tree cleanup run without a console window; closing the launching terminal does not stop the instance.

Use `lbctl autostart status|enable|disable` to inspect or change login/boot startup without stopping the running instance. Select a named instance with `--name mybot`, or an explicit directory with `--dir`. Status reports the mechanism and its unit/plist/registry/Compose location. Explicitly disabling startup persists `autostart: false` in the deployment record: start, restart, and upgrade preserve that preference. On Windows, a normal stop removes the Run entry temporarily; a later start restores it only if autostart was not explicitly disabled. On macOS, disabling removes the login plist without unloading the running job; subsequent manual starts use a detached process. The process-only fallback cannot enable login startup and reports `supported: false`.

New Docker installations use `restart: unless-stopped`. For lbctl-generated Compose deployments, autostart toggles rewrite the Compose restart policy and apply `docker update --restart=...` to existing containers without stopping/recreating them. Disabled instances use `restart: "no"`, including after upgrade. Existing installations without an explicit preference retain their previous policy until changed. Adopted/custom Compose layouts remain readable through `autostart status`, but modifying their startup policy requires editing their Compose configuration directly; lbctl does not regenerate user-owned service definitions.

Core 4.11.x native deployments require exclusive runtime ports 5401 (plugin debugging) and 5410 (Box). Installation and startup reject occupied ports, including an HTTP port overlapping either runtime port. Use Docker for concurrently running multiple instances. The HTTP port is managed by lbctl: select `--port` during installation; for an existing deployment, stop it, update `port` and `endpoint` in `deployment.yaml`, then run `lbctl start`. Editing `api.port` in Core's config alone does not change the managed port. The webhook URL is initialized only before the first `data/config.yaml` exists; subsequent starts preserve a public `api.webhook_prefix` configured by the user.

Install and upgrade probe PyPI indexes concurrently, check for the requested wheel, and sample up to 1 MiB from its download URL. Native installs try up to three indexes. Plugin dependencies use the selected index on both drivers. `--pypi-index` (or `LANGBOT_PYPI_INDEX`) pins one index without fallback. uv and managed Python downloads also sample real assets; `--python-mirror` or `UV_PYTHON_INSTALL_MIRROR` bypasses Python probing. Docker Hub competes with public mirrors; digest verification, saved sources and the official fallback are unchanged. See [Docker image sources](dev-docs/docker-image-sources.md). `doctor` reports source availability. `--region` and `LANGBOT_REGION` are deprecated and do not affect selection.

Update notices read a local cache only; a timeout-bounded detached check refreshes it at most daily. Notices appear only on a terminal, never for JSON/YAML, `CI`, or `LBCTL_NO_UPDATE_CHECK=1`. `status` includes current/latest lbctl and Core versions when cached. `install --output json` includes `url`, `driver`, `instance_dir`, `version`, `name`, `region`, and `service_manager`.

Lifecycle commands send anonymous operation outcomes and redacted failure details directly to LangBot Space, even when Core cannot start. Set `LANGBOT_TELEMETRY=0` or `DO_NOT_TRACK=1` to opt out. See [lifecycle telemetry](dev-docs/telemetry.md) for collected fields, timeout guarantees, and local testing.

Discover and register multiple local LangBot Compose instances:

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

`context list` lists saved contexts and local deployment registrations offline, including matching Compose projects. Add `--discover` to inspect local Compose projects without adopting them or saving contexts. Unreadable projects and projects using multiple Compose files appear in `skipped_projects`. Use `adopt` to register each instance with a distinct record directory and Compose project. Status, diagnostics, lifecycle, logs, and upgrades match the active context/endpoint against all registered deployments; ambiguous matches are rejected.

Use `context use <name>` for both cloud and local instances, or `--context <name>` for a single invocation. Switching works offline and temporary selection preserves the saved current context. Explicit selectors and environment variables retain their existing priority. Legacy single-deployment locators migrate on the next registration, preserving the original fallback directory. Adopting another instance does not change the current context. Older CLI versions cannot read the new registry format.

`install --driver docker` supports independent Compose projects and host port mappings. Defaults remain `--project langbot-lbctl`, `--plugin-debug-port 5401`, and `--adapter-ports 2280-2285:2280-2285`. Use a different `--dir`, `--project`, and HTTP `--port` for each installation. Set `--plugin-debug-port 0` and `--adapter-ports none` to disable those host publications for headless instances:

```sh
lbctl install --driver docker --version <vX.Y.Z> --dir /absolute/path/regression \
  --project regression --port 15301 --profile all \
  --plugin-debug-port 0 --adapter-ports none --dry-run
```

Remove `--dry-run` to install. For plugin development or inbound adapters, select unused host ports instead:

```sh
lbctl install --driver docker --version <vX.Y.Z> --dir /absolute/path/second \
  --project second --port 15302 --plugin-debug-port 15402 \
  --adapter-ports 12280-12285:2280-2285
```

Adapter mappings accept comma-separated `HOST:CONTAINER` pairs or equal-length ranges; container ports are limited to `2280-2285`. Publish only the ports you need, for example `--adapter-ports 12280:2280,12283:2283`. Preflight checks only the selected host ports and Compose project, and rejects overlapping mappings. Container-internal service ports stay unchanged. The generated debug URL follows the selected host debug port. Publication settings are saved with the deployment and preserved during upgrades; legacy deployment records continue to work.

Docker `uninstall --purge-data --yes` removes the managed containers before cleaning data. If container-owned files cannot be removed by the host user, lbctl uses the deployment's Core image in a temporary root container with networking disabled. Backups outside `data/` are preserved. Cleanup failures report the retained path for inspection and manual removal with elevated permissions; data symlinks and custom Compose layouts are not automatically purged.

`adopt` registers an existing Compose deployment for local management while preserving its service configuration:

For Docker installs and `adopt`, `--profile all` includes Box but not the renderer (Compose `default`, or `all` on older files). Use `--profile full` to include the renderer.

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

To inspect a specific managed local deployment, pass its directory to `status`, `doctor`, or `logs`, for example `lbctl status --dir ./langbot`.

Install a new local deployment, or uninstall a deployment while retaining its data:

```sh
lbctl install --version <vX.Y.Z> --profile basic --port 5300
lbctl uninstall --yes
```

For Docker deployments, `lbctl upgrade` upgrades the LangBot service images. CLI-installed and adopted deployments use the same commands:

```sh
lbctl upgrade --version <newer-vX.Y.Z> --dry-run -o json
lbctl upgrade --version <newer-vX.Y.Z> --yes -o json
```

List the recorded backups for one managed local instance without contacting Docker or Core, starting background update checks, or changing files:

```sh
lbctl upgrade backups --dir ./langbot
lbctl upgrade backups --name my-instance -o json
```

Without `--dir` or `--name`, the command matches the selected context to local records, or uses the recorded default when no context is selected. Docker entries use the snapshot's deployment identity and manifest source version. `manifest_payload_bytes` is the sum declared by the manifest, excluding the manifest and unlisted files; it is not disk usage or an integrity check. Unreadable, conflicting or over-1-MiB metadata remains explicit in `issues` and `partial`, with unknown sizes omitted. Native entries report only the observed `data` and `failed-data` directories; without a manifest, source version and size remain unknown. Only the matching current upgrade state supplies a phase, failure step or target version. Historical success, rollback safety and cleanup eligibility are not inferred.

Adopted upgrades replace the images for `langbot`, `langbot_plugin_runtime`, and an existing `langbot_box`, preserving other Compose content, including ports, mounts, environment configuration, comments, and other services. An upgrade pulls and verifies the target image, stops the deployment, backs up data, Compose, the project `.env` when present, and the deployment record, then starts and verifies the target version. Backups and recovery state remain available after failures for inspection with `status` and `doctor`.

If a Docker upgrade stops before switching versions because backup preparation or copying failed, fix the backup problem and rerun `lbctl upgrade --dir DIR --version ORIGINAL_TARGET --dry-run`. Find the original target in `data.runtime.details.upgrade.target_version` from `lbctl status --dir DIR -o json`. Use `--yes` to retry once the plan confirms the same deployment. Failures after the version switch require manual inspection.

Automatic upgrades support services declaring `rockchin/langbot:<tag>` directly, with all data under the Compose directory's `data` bind mount and local SQLite, Chroma, and local storage. Compose configuration, backup scope, and versions are checked before upgrading; the target version is newer than the current version. `--dry-run` shows the plan, and execution verifies the target image. After manually editing adopted Compose content, run `adopt` again for the same target to confirm its updated asset digest.

Local lifecycle commands target deployment instances. Resources such as Bots, Chats, and Skills use the same commands below to manage the context's Workspace.

An existing instance's resources can be managed as soon as its context and API key are configured. Docker adoption is needed for local lifecycle operations, deployment logs, and upgrades.

Human help groups commands by purpose, shows applicable and required flags, and includes common examples. Lists show names and state first while retaining complete IDs. Long names are shortened in tables; wide tables use per-item fields (`COLUMNS` can set the display width). JSON/YAML retains complete names and structured data. Resource lists accept `--filter` for a case-insensitive substring match on names or IDs. Filtering happens in the client; it does not reduce server transfer or choose among duplicate names.

```sh
lbctl bot list --filter my-bot
lbctl bot get <bot-id>             # Follow event_bindings to the bound Agent or Chat
lbctl model list --type llm --provider <provider-id>
lbctl model list --filter deepseek -o json
lbctl bot update --help            # Minimal body example and preflight scope
lbctl schema --summary             # Start with a compact command index
lbctl schema --command bot         # Expand one command group
lbctl schema --command 'bot update'
```

Shell completion reads saved context names and static enums without requesting remote resources. Long commands display elapsed waiting time on stderr in human terminals; redirected and JSON/YAML output remain quiet. Results distinguish preflight, submission, verification, and unverified hidden fields while preserving partial results and exit codes. Where applicable, `meta.next_steps` contains follow-up argument arrays retaining connection selectors, rendered as copyable commands for humans.

<a id="resources"></a>

## Manage resources

Use JSON or YAML files for complex request bodies, with fields matching the LangBot HTTP API. `--file -` reads from stdin.

### Bot and Chat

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

`pipeline apply` uses `uuid` to update an existing Chat. Omit `uuid` to create one. On update, supply the full contents of each top-level `config` section you change. For example, sending only the knowledge bases inside `config.ai` can erase the models and prompts in that section. `--dry-run` checks prerequisites only.

### Knowledge Base

Read one document with `knowledge-base file get <kb-id> <document-id>`. The ID is its `uuid` (or the journal's `document_uuid`), separate from an upload `file_id` or `artifact_id`. JSON/YAML returns the document in `data.file`; human output shows its visible name, UUID and status. Failed, interrupted, missing or future status values remain document data and do not make a successful read fail. The lookup sends one UUID-filtered request and rejects duplicate identities or conflicting returned scope. Older Core may ignore the filter: a unique matching row in a response within the existing limit is accepted, while an oversized or unconfirmed response fails without a second full-list request. The command does not read a local journal or change ingestion. Members can use `--as-member` with the existing read permission.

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

`knowledge-base references` covers saved Chat and Agent settings, Workflow knowledge and Agent nodes, and Bot event routes to those resources. Unresolved targets appear separately. Use `next_offset` as `--offset` to read the next page. Runtime selections can differ.

For a versioned LangRAG base, use the file ID from `kb file list`. Read the current version before editing. Prefer `edit` for small changes. It replaces exactly one matching passage and keeps the rest of the document intact.

```sh
lbctl kb document create <kb-id> --name faq.md --file faq.md --yes
lbctl kb document get <kb-id> <file-id> -o json
# change.json contains {"old_text":"14 days","new_text":"30 days"}
lbctl kb document edit <kb-id> <file-id> --expected-version 1 --file change.json --dry-run
lbctl kb document edit <kb-id> <file-id> --expected-version 1 --file change.json --yes
lbctl kb document versions <kb-id> <file-id>
lbctl kb document version <kb-id> <file-id> 1
lbctl kb document restore <kb-id> <file-id> 1 --expected-version 2 --yes
```

Use `save` with `--file faq.md --expected-version <current> --yes` for a full replacement. The file can be `-` for stdin. A conflict exits with code 6. Read the latest version, reconcile the text and choose a unique passage before retrying. Restoring appends a revision. Creating or saving accepts up to 4 MiB of UTF-8 Markdown. The complete JSON request must fit in 10 MiB, including escapes and other fields. The CLI allows up to 25 MiB for document responses and write receipts to accommodate JSON escaping.

Core updates the index synchronously on create, save, edit and restore. These requests default to a 21-minute timeout. An explicit `--timeout`, `LANGBOT_TIMEOUT` or context timeout takes precedence. If the reply is lost, check `lbctl kb document versions <kb-id> <file-id>` before retrying.

Upload a document, submit ingestion, and wait for completion:

```sh
lbctl knowledge-base ingest <uuid> --file ./document.pdf --wait
```

If Core already returned an `artifact_id` for a document upload, use it to index the stored content and get a task ID. Core accepts plain uploads owned by the current account or API key in the same workspace. For ZIP archives, extract the files and use `--dir`.

Ordinary file ingestion retains an optional `artifact_id` from Core's confirmed upload receipt, separate from the upload `file_id`, document UUID and indexing `task_id`. It appears in human output and JSON/YAML (`data.artifact_id`, or `data.files[].artifact_id` for batch and journal runs), including when later indexing fails. Older Core or non-durable uploads may omit it. Retaining the receipt adds no request and does not automatically ingest the Artifact again; use `--artifact` explicitly when needed.

```sh
lbctl knowledge-base ingest <uuid> --artifact <artifact-id> --wait
```

Repeat `--file` or recursively import a directory with `--dir`. Both can be combined; duplicate paths are submitted once:

```sh
lbctl knowledge-base ingest <uuid> --file ./guide.pdf --file ./faq.md --wait
lbctl knowledge-base ingest <uuid> --dir ./documents --dry-run
lbctl knowledge-base ingest <uuid> --dir ./documents --wait
```

Directory scans skip dot-prefixed files/directories and symbolic links. Each file remains subject to the existing 10 MiB upload limit, including request metadata. The CLI checks all local paths before uploading and submitting files sequentially. `--wait` follows each task, with `--wait-timeout` applied separately to each file. Batch JSON/YAML output retains per-file status, file IDs, task IDs, and errors in `files`, with counts in `summary`; human output shows the same per-file outcomes. Without `--wait`, success means tasks were submitted.

Confirmed file-specific failures allow the remaining files to proceed. An unknown submission, incomplete wait, authentication/permission failure, or incompatible target stops further submissions, preserves completed and unstarted items, and exits nonzero. A default invocation uploads again when repeated. You can submit a ZIP with `--file archive.zip`. Core returns one child task ID for the archive. To confirm that every document finished indexing, extract the ZIP and run `lbctl knowledge-base ingest <uuid> --dir ./documents --wait`.

Use a durable journal to continue the same input group across CLI restarts.

```sh
lbctl knowledge-base ingest <uuid> --dir ./documents --journal ./ingest.json --wait
lbctl knowledge-base ingest <uuid> --dir ./documents --journal ./ingest.json --resume --wait
```

The journal records the instance, Workspace, knowledge base, parser, relative input paths, sizes, SHA-256 hashes, upload IDs, stable document UUIDs, task IDs and confirmation phases. It stores progress without credentials. Each upload and submission has a durable intent recorded before the request, followed by confirmed evidence. Atomic replacement and a cross-process lock protect the journal. An existing journal requires `--resume`, which requires the original complete input group, content, parser and target.

This CLI resumes both journal v1 and v2. Journals stay v1 until a confirmed upload includes a usable `artifact_id`; retaining that ID upgrades the journal to v2. Older CLIs can read v1 journals, but v2 journals with Artifact receipts require this newer CLI. Resuming an old v1 journal preserves its confirmed uploads without re-uploading them to obtain Artifact IDs.

Resume preserves completed documents and reuses confirmed uploads. Submitted and uncertain submissions are checked against knowledge-base documents using the original upload ID stored in `file_name`, then the bound stable document UUID. Journal waiting requests only the matching document records. Older Core versions may return every document. If that response exceeds the CLI’s 1 MiB limit, keep the journal and resume after updating Core. Task IDs can be reused after a Core restart. An upload without a confirmed ID, missing document or ambiguous submission remains unresolved and exits nonzero with its journal preserved. Journal mode requires `knowledge_base.file.list` and individual documents. Extract ZIP archives before using it. The journal and lock are excluded when stored inside `--dir`. `--dry-run` validates the plan without creating a journal or uploading.

#### Retrieval evaluation

Create `cases.yaml` with stable case IDs and expected matches.

```yaml
top_k: 5
cases:
  - case_id: installation
    query: How do I install LangBot?
    expect:
      text_contains: docker compose
      metadata: {source: install.md}
  - case_id: refund-policy
    query: What is the refund policy?
    top_k: 3
    expect: {id: policy-chunk-42}
```

```sh
lbctl knowledge-base evaluate <uuid> --cases cases.yaml -o json > before.json
lbctl knowledge-base evaluate <uuid> --cases cases.yaml --baseline before.json
```

Each case sends one retrieval request using `resource.view`. `top_k` defaults to 5 and is enforced locally on the returned ranking. A single result must satisfy every supplied expectation. `text_contains` is a case-sensitive substring of text content, `id` matches the result ID, and `metadata` recursively matches the supplied keys and values. Metadata arrays use exact ordered equality.

The report retains every case with `passed`, `failed`, `error`, `cancelled` or `not_started` status. Hit rate is passed cases divided by successfully evaluated cases, including empty retrievals as misses. `empty_result` identifies empty retrievals, while `score_missing_count` counts returned results whose score is absent or null. Assertion failures exit nonzero. Service errors and cancellation preserve completed and remaining case records.

The baseline accepts this command's JSON envelope, including a prior run with failed assertions. It validates the instance, Workspace, knowledge base, case IDs, queries, expectations and effective top-k before submitting retrievals. Case ordering may change. Comparison reports improved, regressed and stable cases, plus cases with incomplete execution as `not_comparable`. The hit-rate delta is null when the two runs completed different sets of cases.

Member sessions use the instance identity reported by the current Workspace. Baseline comparison requires confirmed instance and Workspace identities in both runs and validates them before retrieval requests. Older member responses with no instance identity support standalone evaluation. Journal ingestion requires the instance identity before uploading.

### Provider and Model

Before retiring an LLM, use `lbctl model chats <uuid>` to find visible Chats in the current workspace that select it as a primary or fallback model. You can still look up a deleted model by its original UUID. If any Chat cannot be checked, `-o json` reports `complete: false` and marks that row with `role: unknown`. This checks saved Chat settings only. Agents, workflows and session overrides are outside its scope.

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

Model types are `llm`, `embedding`, `rerank`, `asr`, and `tts`. Provider and model output uses server-side redaction and client-side field filtering. Model scanning returns structured results.

With a model UUID, `model test` calls the saved model. A saved LLM also accepts a file containing only `{"extra_args":{"temperature":0.3}}`. Omit the UUID to exercise a draft without saving it. A live test calls the provider and can incur charges. Use `--dry-run` to check the input and connection without calling the provider.

Draft tests require `provider_secret.manage` in the bound workspace. Testing a saved model also requires `resource.view` to read the selected model.

For an inline provider, the draft contains `name` and a `provider` object with `requester` (for example `openai-chat-completions`), the endpoint in `base_url`, and any credentials that endpoint requires. Embedding and rerank drafts use an inline provider. ASR and TTS can also use `{"name":"my-model","provider_uuid":"<saved-provider-uuid>"}`. For a signed-in Codex LLM, use its saved provider UUID so Core can use that identity. The CLI does not fetch provider credentials.

### Plugin and Skill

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

To recover a Skill, choose a retained revision and use `current_revision` as `--base-revision`. The list shows up to 25 revisions per page by default, sorted by SHA. The timestamp records when Core first stored the content, including imports. Pass a non-null `next_after_revision` to `--after-revision` for the next page. If the instance cannot list its history, use a revision you saved from `skill get` or `skill push`.

Preview the file changes with `--dry-run`. Core with `skill.revision.restore` activates the retained revision directly and lbctl reads back the current SHA. On older Core versions, lbctl previews the saved ZIP (up to 10 MiB) and publishes only if the preview reproduces the requested SHA. A changed base revision stops the restore.

```sh
lbctl skill revisions demo
lbctl skill revisions demo --after-revision <next_after_revision> -o json
lbctl skill restore demo --revision <previous> --base-revision <current> --dry-run
lbctl skill restore demo --revision <previous> --base-revision <current> --yes
```

For marketplace plugins, `upgrade --wait` reads the running version, initialization state and component count. Pending permissions produce a nonzero exit and a review command. Add `--confirm-permissions` to grant all declared permissions and wait for initialization. An unchanged version is reported explicitly.

Skill installation with `--dry-run` uses a server-side preview. Plugin installation, upgrade, and deletion support `--wait` to follow asynchronous tasks.

When `plugin get` reports `tombstoned`, `plugin restore` reuses that one installation, including its saved configuration, permissions and enable setting. The preview checks the target without starting a task. Use `--wait` to verify the result. Disabled plugins stay disabled. API keys need Core to advertise `plugin.restore`.

`skill install upload --dir` packages a local directory, including relative paths and hidden files. It skips `.git`, rejects symbolic links, and enforces the 10 MB ZIP upload limit. Choose one of `--file` and `--dir`.

`skill push` updates an existing Skill from a complete local directory, including binary resources and executable modes. Files absent from the directory are deleted in the new publication. Read the current revision before editing and pass it explicitly with `--base-revision`. The `name` in `SKILL.md` must match the command argument. `--dry-run` validates the package and reports added, modified and deleted paths, the proposed revision and publication permissions. Publishing requires `resource.manage` and `resource.view`, then verifies the resulting revision with a readback. A revision conflict requires reviewing and merging the latest package before retrying. Core must advertise `skill.package.preview` and `skill.package.publish`.

Skill reads include `revision` when provided by Core. For edits based on a previous read, pass that revision with `--base-revision` for file writes or `base_revision` in an update request. A conflict preserves the server content and returns `skill_revision_conflict`. Read the latest content, merge your changes, and retry with the latest revision. Omitted revisions use a fresh read before writing. Use `skill package get <name> -O skill.zip` for large packages. lbctl verifies any ZIP checksum and size supplied by Core before replacing the destination. The output includes the publication metadata and the number of bytes saved.

Use `OWNER/REPO --branch REF` for branch installs. Core downloads the branch using its configured GitHub source. Omit `--subdir` when the plugin is at the repository root. After `--wait`, use `lbctl plugin permissions get <author> <name>` to review the installed plugin.

For a GitHub release, pass `--file` with `owner`, `repo`, `release_tag`, and either `release_id`/`asset_id` or `asset_url`. For URL input, the CLI queries the GitHub release and submits the same ID-based request as WebUI. GitHub metadata requests are separate from Workspace authentication; dry-run performs preflight checks. Example:

```yaml
owner: langbot-app
repo: langbot-plugins
release_tag: 0.0.1.alpha.1
asset_url: https://github.com/langbot-app/langbot-plugins/releases/download/0.0.1.alpha.1/langbot-team-GoogleSearch-0.1.2.lbpkg
```

Plugin configuration updates wait for readback after reload within a bounded timeout. Deletion supports both running plugins and installations that failed to start.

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

Use the server name to check its saved connection. To try a new endpoint before saving it, pass a draft file with `name`, `mode` and the connection settings.

```yaml
name: staging
mode: remote
extra_args:
  url: https://mcp.example.com/mcp
```

The test enables a temporary copy for the duration of the probe, even when the file contains `enable: false`. The existing `test _ --file server.yaml` form runs the same draft test.

## Writes and tasks

Writes verify the saved context, Workspace binding, actual identity, permissions, capabilities, and required resource prerequisites. General rules:

- `--dry-run` performs preflight checks; Skill installation uses a server-side preview.
- Deletion requires explicit `--yes` confirmation.
- Verifiable writes read back the resource after completion.
- Uncertain request outcomes return `result_unknown` for inspection before deciding the next step.
- Multi-step operations retain created resources or `task_id` values for progress tracking.

Bot/Chat reads retain ordinary configuration and mask credentials with `***`. Creates, updates, and Chat copies compare observable fields on readback; mismatches return `verification_failed`. `verification.observable_fields_match` describes the comparison, while `unverified_fields` lists masked fields. `verified` is true only when every checked field is verifiable and matches. Bot updates preserve existing credentials for exact `***` placeholders; placeholders that cannot be safely restored are rejected before updating.

Query asynchronous tasks independently:

```sh
lbctl task list
lbctl task list --type <type> --kind <kind>
lbctl task get <task-id>
lbctl task get <task-id> --wait --wait-timeout 10m
```

If a local wait times out, you can check progress with `task get`. If lbctl reports `task_identity_changed`, Core has reused the task ID. Check the affected resource to find out how the original operation ended.

## Privacy

Lifecycle commands report anonymous outcomes and redacted errors to Space; set `LANGBOT_TELEMETRY=0` or `DO_NOT_TRACK=1` to opt out. See [lifecycle telemetry](dev-docs/telemetry.md) for collected fields and delivery limits. Existing requests to your own LangBot include a client identifier (`lbctl/<version> (<os>/<arch>)`) and the canonical command path, without arguments or flag values. Managed deployments record `LANGBOT_DEPLOY_SOURCE=lbctl` and the CLI version in `LANGBOT_DEPLOY_TOOL_VERSION`; upgrades refresh these values while preserving your other environment settings. Core-side telemetry is controlled separately by `space.disable_telemetry`.

## Controlled API access

`api get/post` calls operations registered in the built-in registry:

```sh
lbctl api get '/api/v1/system/tasks?kind=plugin'
lbctl api post '/api/v1/knowledge/bases/<uuid>/retrieve' --file query.yaml
```

Use dedicated commands for Provider/Model management, installation, testing, and other sensitive operations. `raw` provides compatibility reads of `/api/v1/system/info`.

<a id="automation"></a>

## Output and checks

The default output is concise and human-readable. Automation can use `-o json` or `-o yaml` for complete structured results. Success and error results go to stdout; diagnostics go to stderr.

`status` summarizes the active environment and keeps identity-mismatch and recovery warnings visible. Add `-o json` or `-o yaml` to the same command for full instance/Workspace IDs and deployment paths. A fetched capability list does not mean every operation is supported; inspect `capabilities` for individual operation states.

| Exit code | Meaning |
|---|---|
| 0 | Success |
| 2 | Input or configuration error |
| 3 / 4 / 5 | Authentication error / permission denied / not found |
| 6 | Unmet prerequisite or conflict |
| 7 | Network, TLS, timeout, or cancellation |
| 8 | API or protocol incompatibility |
| 9 | Deployment recovery required |
| 10 | Unclassified server or internal error |

```sh
make check
make cross-build

# Read-only diagnostics against a running Core.
LBCTL_TEST_ENDPOINT=http://localhost:5300 \
  go test ./internal/integration -run TestLiveCore -v
```

`make cross-build` generates amd64/arm64 binaries for macOS, Linux, and Windows, plus `dist/checksums.txt`.

Agent-friendly command discovery and shell completion:

```sh
lbctl schema
lbctl schema --command plugin.install.github
lbctl completion bash
```

## RAG configuration discovery

These commands use Core's corresponding capabilities and require `resource.view`. Output supports `-o json` and `-o yaml`.

```sh
lbctl knowledge-engine list
lbctl knowledge-engine creation-schema author/engine -o yaml
lbctl knowledge-engine retrieval-schema author/engine -o json
lbctl knowledge-parser list --mime-type application/pdf
```

Select a `plugin_id` from the engine list. The creation schema defines knowledge-base creation settings, and the retrieval schema defines query settings. Use `knowledge-base create`, `ingest`, and `retrieve` for ingestion and retrieval.

## Chat extension bindings

```sh
lbctl pipeline extensions get PIPELINE_UUID -o json
```

`pipeline extensions update PIPELINE_UUID --file extensions.yaml` **replaces all bindings**. All eight fields below are required. Use `extensions get` to inspect current bindings and available resources, and retain every item you want to keep. Updates are verified by readback; `--dry-run` checks input and prerequisites.

This example clears all four explicit binding lists and turns off every enable switch.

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

Empty arrays with `enable_all_*: false` leave that extension type unbound; `true` enables all available extensions of that type. Plugin entries use `{author: author, name: plugin}`; MCP Server entries use `uuid` from `available_mcp_servers`; Skill entries use `name` from `available_skills`. An MCP Resource entry looks like `{server_uuid: SERVER_UUID, uri: "docs://guide"}`. `mcp_resource_agent_read_enabled` controls Agent resource listing, reading, and inclusion of bound resources in context.

Updates require `resource.manage` and `resource.view` permissions, and the corresponding Core capability.

## Single-turn Chat test runs

```sh
lbctl pipeline run PIPELINE_UUID --message 'Answer this question using the knowledge base' --timeout 2m -o json
```

Test runs require `runtime.operate` and `resource.view`. They call the configured models and tools. Each run creates a fresh session. Results include the reply, session ID, query ID, and available message IDs; failures return a nonzero exit code.

Core waits up to 60 seconds. The CLI allows two minutes for the run response by default. Set `--timeout`, `LANGBOT_TIMEOUT`, or the saved context timeout to change that wait. A failed run with a recorded message ID can be inspected with `lbctl monitoring message MESSAGE_ID`. When Core returns a session ID after a timeout, use `lbctl monitoring messages --pipeline PIPELINE_UUID --session SESSION_ID`. An empty result leaves the execution status unknown. If the connection ends before a receipt arrives, search by Chat and time in monitoring before considering another run.

Core declares the `pipeline.run` capability; use `--dry-run` to check prerequisites.

## Application runtime diagnostics

Query runtime records, failed message details, and call errors in the current API Key's Workspace using the corresponding Core capabilities.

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

`monitoring trace` collects the selected Bot and session's messages, executions, routing evidence, model/tool calls, generated outputs and platform deliveries. It follows explicit record IDs and pages every execution section. The report contains status/error projections and record locators. Use each locator's operation/input to inspect full details. `--since` selects a lookback window, and linked details preserve their full record chain. The default covers accessible session history, with `--timeout` bounding collection.

`first_error` identifies the earliest timestamped confirmed failure when ordering is established. Unknown failure timestamps or tied earliest records produce `first_error=null` and `error_ordering=undetermined`. `errors` retains all confirmed failures, with untimed evidence also listed in `unordered_errors`. Untimed failures, legacy context, missing links, changed/deleted records and incomplete pages appear in `issues` with `partial=true` and a nonzero exit code. Successful generation and platform delivery have separate records. Unlinked historical replies appear as `session_context`. Related records retain their execution identities and `record_source` distinguishes record namespaces.

Runtime-record queries require `resource.view`. Lists support `--limit 1..500` and `--offset`, subject to Core's limits. `--start-time` and `--end-time` use ISO 8601. See each command's `--help` for filters.

`monitoring watch` emits new and changed executions keyed by source and ID. Its initial replay uses `--since` (default `15m`) or an absolute `--start-time`. Subsequent completed list scans use a rolling 15-minute window. Tracked active executions continue through budgeted detail reads, including a terminal status and reply arriving after their creation time leaves the list window. Agent ledger status and directly recorded delivery evidence have separate fields. Chat ledger status is `unknown`. `delivery_status` reports `unknown`, `recorded_success`, `recorded_failure` or `mixed`, with record locators in JSON/YAML.

The default watch continues until Ctrl+C. HTTP requests retain their configured timeout, and an explicit global `--timeout` limits the watch lifetime. Polling defaults to `5s`. Each round fixes its end time and initial list count, reads up to `--max-pages` list pages (default `10`, 100 rows each), and makes up to `--max-details` delivery requests (default `20`). Detail work rotates fairly, carrying long delivery page cursors across rounds. Recent executions, including those with an existing reply, receive delivery refreshes for 15 minutes after their recorded finish time, or creation time when the finish time is missing. Active executions remain eligible within the request budget. Reports include `delivery_watch_until`, `delivery_watch_expired`, the current `scan_start_time`, deferred work and truncation counts.

The cache holds at most `min(max-pages, 10) * 100` executions and 1000 delivery records per execution. Capacity losses, incomplete pages and source failures produce `partial=true`. Normal retirement of terminal executions outside the declared window appears in expiry/eviction counters. `last_complete_start` and `last_complete_end` describe the completed snapshot window. JSON emits a stream of envelopes and YAML emits separate documents, with execution changes, round progress and a final summary. Ctrl+C and timeout return a nonzero result containing a resumable command. Restarting with the printed `--start-time` replays its window and can repeat earlier observations. Transient read failures reconnect using the retained window and in-process deduplication. These are polled observations of execution and delivery records.

## Sandbox configuration and diagnostics

Workspace sandbox configuration uses Core's `workspace.sandbox.get/update/reset/check/test` capabilities.

```sh
lbctl sandbox config get --refresh
lbctl sandbox config update --file sandbox.yaml --dry-run
lbctl sandbox config update --file sandbox.yaml --yes
lbctl sandbox config reset --dry-run
lbctl sandbox config reset --yes
lbctl sandbox config check --file e2b.yaml --e2b-api-key-env E2B_API_KEY
lbctl --timeout 2m sandbox config test --file e2b.yaml --e2b-api-key-env E2B_API_KEY --yes
```

Example `sandbox.yaml`:

```yaml
backend: docker
limits:
  timeout_sec: 60
  max_sessions: 2
```

Updates accept `backend: docker/e2b/nsjail`, with optional `e2b` and `limits`. E2B fields are `api_url`, `sandbox_url`, `template`, and `api_key`. Prefer injecting the private key with `--e2b-api-key-env`, or supply the request body via `--file -`. Body and environment-key inputs cannot be combined. The Workspace `--api-key-stdin` remains available but cannot share stdin with `--file -`. Queries expose only `api_key_configured`; the CLI never stores the private key in its context. Core determines credential retention and when changed addresses require a new key.

A check/test draft such as `e2b.yaml` contains `{"e2b":{"api_url":"https://api.example.com","sandbox_url":"https://sandbox.example.com","template":"base"}}`. Omit the file to use Core's current E2B configuration. `check` neither saves nor creates a sandbox. Explicit `test --yes` consumes E2B capacity and may incur charges: Core creates a temporary sandbox, executes a validation command, and cleans it up. HTTP 200 alone is not success; unconfirmed creation, execution, or cleanup exits nonzero with backend diagnostics retained. The CLI does not retry these operations automatically.

On Core instances with a managed sandbox, use `{"e2b_source":"platform"}` with `check` to check connectivity. Use `{"backend":"e2b","e2b_source":"platform"}` with `update` to switch without clearing saved Workspace credentials or limits. Omit the `e2b` draft and key. Change `platform` to `workspace` to reuse your own saved connection.

Platform sandboxes only support `check`. A successful `test` requires actual execution and cleanup. When explicitly selecting `workspace` for a test or with an `e2b` draft, supply a key via `--e2b-api-key-env` to prevent fallback to a deployment key. Omit the selector to keep Core's default behavior.

`reset --yes` clears the Workspace backend, E2B credentials, and resource-limit overrides so new tasks inherit deployment defaults. It reads the configuration back to verify the reset. `reset --dry-run` checks prerequisites.

Queries require `workspace.view`. Updates, resets, checks, and tests require `workspace.update`. Updates and resets also require `workspace.view` and the get capability for independent readback verification. Hidden key values remain unverified; only their configured status is visible. Saved settings apply to new tasks; existing tasks and MCP connections retain their configuration snapshots.

Limits include `timeout_sec`, `idle_ttl_sec`, `max_sessions`, `cpus`, `memory_mb`, `pids_limit`, and `workspace_quota_mb`. Inspect `limit_caps`, per-backend `limit_capabilities`, and deployment policy with `config get`. The CLI checks advertised support and upper bounds while Core remains authoritative for configuration semantics. `--dry-run` neither saves nor creates a test sandbox and does not guarantee full server-side validation. These commands require matching Core routes and Box SDK/Runtime support; older versions return capability or compatibility errors.

```sh
lbctl sandbox status
lbctl sandbox sessions
lbctl sandbox errors
```

Sandbox queries read the current Workspace: status requires `resource.view`; sessions and errors require `audit.view`. Managed sandboxes use server-side admission checks. Status includes `enabled`, `available`, and server-provided explanations.

Core declares the corresponding capabilities; output supports `-o json` and `-o yaml`. `enabled: false` means disabled; `enabled: true` with `available: false` means unavailable.

## Operation commands

New commands use `POST /api/v1/operations/<id>`, with SSE at `/<id>/stream`. They check `operation.invoke` (plus `operation.stream` for streams). Older Core versions return `incompatible` (exit 8), identifying the required Cloud/new Core capability, without guessing alternative routes. Existing commands retain their v4.11.8-compatible routes, including `monitoring embedding-calls`, `mcp-server resource-templates`, and file-based marketplace installation.

```sh
lbctl op list --domain agent --search run
lbctl op describe agent.create
lbctl op call agent.list -o json
printf '%s' '{"agent_data":{"name":"demo","config":{}}}' | lbctl agent create --file - --yes
lbctl agent runs list <agent-uuid>
lbctl monitoring executions --file filters.json
lbctl op stream <streaming-operation-id> --file input.json --yes
lbctl agent debug <agent-uuid> --file debug.json --yes
lbctl agent debug <agent-uuid> --message 'Hello' --yes
lbctl agent debug <agent-uuid> --message 'Summarize the attachments' --attach ./report.pdf --attach ./image.png --yes
```

Repeat `--attach` to upload local files with the same caller identity used for debugging. It also works with `--file`, merging uploaded IDs into `payload.artifact_ids`. Each local file is limited to 10 MiB, with at most 20 distinct references in total. An upload failure prevents the debug run. Timeouts do not trigger an automatic rerun. Debug events stream as they arrive. For ordinary Agents, Core supplies authorized attachment references to the Runner. The Runner and model determine how their content is read. Command processors consume only text, so omit `--attach` when debugging one.

When a command processor reports a failed run, `agent debug` exits with code 10 and includes the run ID in its final receipt when Core provides one.

`agent debug --message` sends text as `payload.text`. Choose one of `--message` and `--file`.

Follow an existing run with `lbctl agent runs watch <agent-uuid> <run-id>`. Each event carries its sequence. Pass the last emitted sequence to `--after-sequence` to continue after an interruption. Set the total observation time with `--timeout 5m`.

Use a saved member session for device login and Assistant conversations.

```bash
lbctl provider codex login <provider-uuid> --yes
lbctl assistant chat --message 'List my bots' --yes -o json
lbctl assistant chat <conversation-id> -o json
lbctl assistant chat <conversation-id> --choose bot=new --choose model=model-2 --revision 1 --yes
lbctl assistant chat <conversation-id> --approve --revision 1 --yes
```

Device login prints the verification URL and code before polling. Use `--wait-timeout` to limit the wait. In a terminal, `lbctl assistant chat` prompts for messages and shows each proposed tool batch. For scripts, inspect the pending calls and pass their current revision with `--approve` or `--reject`. A disconnected chat can be inspected by its conversation ID.

When the Workspace Assistant returns `status: choice`, read the field keys and option IDs in `choice_plan.fields`. Pass one `--choose` per field with that plan’s revision. If the next turn proposes a write, review its new revision before approving it.

To switch one existing Bot route, get its binding ID with `lbctl bot get <bot-uuid>`. Preview with `lbctl bot routes bind <bot-uuid> --binding <id> --agent <agent-uuid> --dry-run`, then apply with `--yes`. Use `--pipeline` for a Chat target or `--workflow` for a workflow. This command requires the Core `bot.routes.bind` operation.

### Bot policies and commands

Start with `lbctl -o json bot get <id>`. Copy the complete `data.bot.message_policy` or `data.bot.command_settings` into an update file under the same field name; omit unrelated top-level fields. To edit a route override, copy the complete `event_bindings` list and edit the selected route's `policy`. Set it to `null` to inherit the bot default. Apply with `lbctl bot update <id> --file update.yaml`.

- `message_policy.plugins`: use `{"enable_all":true,"plugins":[]}` or set `enable_all` to `false` and select `[{"author":"example","name":"demo"}]`.
- `command_settings`: edit `enabled`, `prefixes`, `builtin` (e.g. `{"version":{"enabled":true,"permission":"admins"}}`), `denied_reply` (`silent` or `notice`), and `plugin_permissions` (e.g. `{"example/demo/echo":"everyone"}`). Manage administrators with `bot admins`.
- `lbctl bot upgrade list` shows the current items and offered actions. Use `bot upgrade action <item_id> <action> --yes`, `bot upgrade confirm <item_id> --yes` or `bot upgrade confirm-all --yes`.
- `lbctl monitoring executions` returns the handling category (`ai`, `command`, `plugin` or `policy`). Inspect the policy layer/item, command kind/name, permission denial or hook on each row.

`op call` accepts an optional JSON/YAML object via `--file path` or `--file -`, defaulting to `{}`; `op stream` requires `--file`. Generic calls obtain risk and execution mode from `op describe`; catalog-hidden IDs already registered by this CLI use their built-in contracts. Unknown hidden IDs remain unavailable. Writes and high/dangerous-risk operations require interactive confirmation or `--yes`. Friendly commands use their registered operation contracts and the same confirmation rule. Stdin cannot simultaneously supply a request body, an API key, or a confirmation answer. Streams emit each event immediately in the selected format, then a completion result; errors or disconnection before `done` fail without retrying.

Friendly positionals populate Core input fields; remaining fields go in `--file`. Bodies are **operation inputs**, not legacy HTTP payloads: agent creation uses `{"agent_data":{...}}`, debug uses `{"payload":{...}}`, and `monitoring execution <id>` needs `{"source":"agent"}` or another Core execution source. Conflicting positional/body IDs fail locally. `--help` lists input field names; `op describe` supplies schemas for catalog-visible operations. All commands support concise output and `-o json|yaml`. Every Core request carries the canonical `X-LangBot-Client-Command` name.

### Command reference

`lbctl schema --summary` is the complete offline index. Use `lbctl schema --command "agent create"` for flags/safety requirements and each group's `--help` for positionals.

| Group | Commands |
| --- | --- |
| Connection/deployment | `context`, `whoami`, `capabilities`, `status`, `doctor`, `version`, `install`, `adopt`, `start`, `stop`, `restart`, `upgrade`, `uninstall`, `logs` |
| Generic | `op list/describe/call/stream` |
| Agent | `list/get/create/update/delete/metadata`, `runs list/events`, `debug` (stream) |
| Workflow | `workflow list/get/options/create/update/copy/delete/test`, `workflow executions list/get`, `workflow versions list/get/restore`, `workflow table list/get/create/update/delete`, `workflow table rows list/add/update/delete` |
| Schedule | `schedule list/get/preview/create/update/pause/resume/trigger/archive/delete`, `schedule runs`, `schedule runs cancel` |
| Plugin | Existing list/get/config/logs/delete/upgrade; `permissions get/confirm`, `search`, `readme`, `debug-info`, `config-file upload/delete`, `github releases/assets`, `page-action`, `install local/github/marketplace` |
| Bot | Existing CRUD; `routes preview/status`, `message send/test`, `logs`, `runtime`, `admins list/add/delete`, `group-filter preview/apply`, `setup <platform> start/status/cancel` |
| Monitoring | Existing messages/llm-calls/tool-calls/embedding-calls/sessions/errors/message/session; `overview`, `executions`, `execution`, `tokens`, `inflight`, `feedback list/stats`, `export <kind>`, `session analysis/reset` |
| Chat | Existing CRUD/copy/apply/extensions/run; `metadata`, `defaults`, `chat history/reset/connections/broadcast`, `migration preview/execute` |
| Model | `list/get/create/update/delete/test --type llm\|embedding\|rerank\|asr\|tts`, `default get`, `starred get/set` |
| Provider | Existing CRUD/scan-models; `models count`, `codex start/poll/status/cancel/disconnect` |
| Skill | Existing CRUD/files/preview/install; `directory scan/import`, `reload`, `package get`, `github preview`, `zip preview` |
| MCP server | Existing CRUD/resources/resource-templates/logs/test; `runtime` |
| Knowledge | Existing knowledge-base/engine/parser commands; `knowledge-base migration preview/execute` |
| Discovery | `adapter list/get`, `requester list/get`, `tool list/get`, `extension list`, `stats` |
| API key/webhook | `api-key list/get/create/update/delete`, `webhook list/get/create/update/delete` |
| Settings | `governance get/update`, `operation-logs list/filters/export` |
| Workspace | `current/get`, `language get/update`, `member list/update/remove`, `invitation create/list/revoke` |
| Assistant | `list/get/create/turn/run/stream/stop` |
| File | `file image upload/get` |
| System | `storage-analysis`, `model-availability`, `model-recommended`, `plugin-status` |
| Other existing groups | `task`, `sandbox`, `api`, `raw`, `schema`, `completion` |

Bot setup platforms: `dingtalk`, `lark`, `qqofficial`, `slack`, `wecombot`, `weixin`; QR/authorization information is printed as text. Export kinds: `messages`, `sessions`, `errors`, `llm-calls`, `embedding-calls`, `feedback`. `assistant run` invokes `assistant.run.start`; `assistant stream` uses SSE. ASR/TTS commands probe the model list route for saved models. If Core omits the draft test from its catalog, the CLI checks the test route with `OPTIONS`. Unfiltered `model list` keeps its existing three-type aggregate.

### Plugin permissions

```sh
lbctl plugin install marketplace <author> <name> --version 1.2.3 --wait
lbctl plugin install local --file plugin.lbpkg --confirm-permissions
lbctl plugin install github --file github.json --confirm-permissions
lbctl plugin permissions get <author> <name>
lbctl plugin permissions confirm <author> <name> --yes
lbctl plugin permissions confirm <author> <name> --capability storage.plugin --operation agent.list --yes
```

When `plugin permissions get` reports pending confirmation, its human, JSON, and YAML output includes an optional WebUI extensions URL and the target Workspace. Review permissions there with an authorized account, or use `plugin permissions confirm`. Run the command again after approval to check the resulting state.

Confirmation grants all declared permissions unless individual IDs are supplied. Compatibility-mode plugins always receive the complete declared set. Core checks each grant against the API key's own permissions. `--confirm-permissions` implies waiting for successful installation, confirming, and verifying that the plugin is enabled. It requires `plugin.permissions.confirm_api_key` and `operation.invoke`; failure never proceeds to confirmation. Local/GitHub identity comes from the package manifest, not the filename/repository name. GitHub confirmation downloads the selected public release asset to inspect its manifest without sending the Workspace key to GitHub.

### Core access boundaries

The catalog is filtered by permission, principal, and exposure; it is not every friendly command. Catalog-hidden operations already known to the CLI can still be invoked using their fixed contracts; Core remains the authorization authority. Workspace members/invitations, provider Codex, Assistant, Chat migration, and knowledge-base migration automatically use a member session, including equivalent `op call/describe/stream` IDs. Other commands default to API keys even when a member token is configured; `--as-member` explicitly selects the member session. Knowledge migration `preview` uses `/api/v1/knowledge/migration/status`.

### Capture a newly issued API key

Core returns a new Workspace key once, during creation. To issue a read-only key, put `{"name":"ci-reader","scopes":["resource.view"]}` in `key.json` and run the following shell command with an identity that has `api_key.manage`.

```sh
LANGBOT_CI_KEY=$(lbctl api-key create --file key.json --key-stdout --yes) || exit 1
```

The command writes the new key and one newline to stdout. Scripts that previously read `.data.key` from JSON should switch to this form. Ordinary human, JSON and YAML output masks the key, including `op call api_key.create`. After an interrupted request, check `lbctl api-key list` before creating another key.

### Workspace invitations

Sign in with `lbctl auth login` as a member with `member.invite` in the selected workspace. In a file such as `invite.json`, set the recipient and role, for example `{"email":"teammate@example.invalid","role":"viewer"}`.

```sh
lbctl workspace invitation create --file invite.json --yes
lbctl workspace invitation list
```

The receipt reports whether Core sent the email. If email is unconfigured or delivery fails, the CLI displays the one-time link when both stdin and stdout are terminals so you can give it to the recipient privately. JSON, YAML, pipes, redirected output and `op call workspace.invitation.create` mask the token and link.

If a script needs the link, capture it **when creating the invitation**. Scripts previously reading `.data.link` can capture it directly in a variable.

```sh
INVITE_LINK=$(lbctl workspace invitation create --file invite.json --link-stdout --yes) || exit 1
```

The command writes one URL to stdout and sends errors to stderr. If the request is interrupted, check the invitation list before resending. A replacement invitation to the same address revokes the earlier pending link.

### Member sessions

```bash
lbctl auth login --email you@example.com
lbctl auth login --email you@example.com --password-stdin < password-file
lbctl auth login --email you@example.com --totp
lbctl auth set-token --stdin < token-file
lbctl workspace member list
lbctl op list --as-member
lbctl auth logout
```

For a member with access to multiple Workspaces, list the names and IDs on the target Core and bind the intended ID to a saved context. For example, with a context named `team`, run:

```bash
lbctl --context team auth login --email you@example.com
lbctl --context team workspace list
lbctl context update team --expect-workspace <uuid>
lbctl --context team --as-member whoami
```

Replace `<uuid>` with the ID of the desired Workspace, especially when names are identical. Listing uses the member session even if the context also has an API key. Bind the context once to select that Workspace for subsequent member commands. The final `whoami` checks the identity returned by Core. API keys use their server-assigned Workspace.

The first login saves the URL: `lbctl auth login --endpoint http://<host>:5300 --email you@example.com`. Later commands use that login when the context has no API key. The only Workspace of the account is selected automatically; an account with several selects one once as shown above. Password and TOTP/recovery-code prompts hide input; `--totp` completes Core's challenge, including when the password comes from stdin and a controlling terminal is available. Tokens are stored as the optional `user_token` field in the current context's credential-bearing configuration file, atomically written with mode `0600`. API keys remain references to environment variables or private local deployment files. `LANGBOT_USER_TOKEN` overrides the saved token. Tokens are masked in output; never pass passwords or tokens as command-line arguments.

Cloud disables password login (`password_login_disabled`). Sign into the target Workspace's WebUI, open browser developer tools → Application/Storage → Local Storage for that origin, and copy the `token` value. Paste it into `lbctl auth set-token --stdin` (finish stdin with EOF), or supply it through a protected stdin pipe. Treat it as a password and do not share it in logs or screenshots. The CLI does not refresh sessions: when the token expires or Core rejects a member request with 401/403, the error is `requires_member_session` (exit 3); log in again or import a fresh WebUI token. Missing tokens fail before any network request. `auth logout` removes the saved token; also unset `LANGBOT_USER_TOKEN` if exported. It does not revoke other browser sessions. Member permissions and Workspace binding are checked against `/api/v1/workspaces/current`; API-key-only system discovery endpoints are not used for member operation calls.

### Upload an Artifact

Upload a local file (up to 10 MiB) once to reuse it across Agent debug sessions or knowledge bases. The result includes the Artifact `id` and Core's expiry time. Use the same workspace and identity when passing that ID to another command.

```sh
lbctl artifact upload --file ./guide.pdf --yes
```

### Collect explicit Artifacts

Create a JSON/YAML manifest with IDs returned by Core and optional local filenames.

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

`--manifest -` reads stdin. Names default to `ID.bin`, with a SHA-256-of-ID fallback for unsafe filenames. Explicit names are portable single filenames of at most 255 bytes. Paths, device names and trailing dots/spaces are rejected. Names must be unique ignoring case. Duplicate IDs with the same filename are fetched once and retain an occurrence count. Conflicting filenames for the same ID fail input validation before network access.

Collection uses `resource.view` and the same captured API-key or member identity for each metadata and content request. Core authorizes every ID in both phases. Server-supplied names are retained as metadata. Local output paths derive from the manifest. Downloads are bounded by Core's 10 MiB limit and verified against metadata size and SHA-256, including binary and empty content. Verified temporary files are published with a no-replace hard link inside the output directory, requiring filesystem hard-link support. Existing matching files are authorized, downloaded and verified again. Existing different files produce `artifact_destination_conflict`.

Human and JSON/YAML reports retain each ID, destination, stage, expected size/digest, received byte count/digest and structured error. Failed items leave completed files available, and HTTP 400/403/404/410, size limits and interrupted transfers retain their evidence. Cancellation preserves completed and unstarted item records. A partial failure exits nonzero.

### Binary files

Binary uploads keep the existing multipart routes. `file image get <key> -O image.png` downloads original bytes from `/api/v1/files/image/<key>`, including on Core v4.11.8 without `operation.invoke`. Without `-O`, it writes binary stdout only when stdout is not a terminal. This command emits no JSON success envelope. When stdout carries the image, errors go to stderr. An HTML or JSON response leaves an existing output file intact.

With Core's `operation.binary_base64` support, `op call file.image.get --file request.json` preserves the base64 fields as JSON (`output_schema` marks them with `contentEncoding: base64`). Add `--decode-binary content -O image.png` to decode the named top-level field into a file instead. Both flags are required together. The system wizard is excluded because it manages WebUI onboarding state rather than a headless resource workflow.
