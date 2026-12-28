package command

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/redact"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type operationCommand struct {
	path      string
	id        string
	arguments string
	stream    bool
}

var issuedAPIKey = regexp.MustCompile(`^lbk_[A-Za-z0-9_-]+$`)

var friendlyOperations = []operationCommand{
	{"workflow list", "workflow.list", "", false},
	{"workflow get", "workflow.get", "workflow_uuid", false},
	{"workflow options", "workflow.options", "", false},
	{"workflow create", "workflow.create", "", false},
	{"workflow update", "workflow.update", "workflow_uuid", false},
	{"workflow copy", "workflow.copy", "workflow_uuid", false},
	{"workflow delete", "workflow.delete", "workflow_uuid", false},
	{"workflow test", "workflow.test", "workflow_uuid", false},
	{"workflow executions list", "workflow.execution.list", "workflow_uuid", false},
	{"workflow executions get", "workflow.execution.get", "workflow_uuid execution_uuid", false},
	{"workflow versions list", "workflow.version.list", "workflow_uuid", false},
	{"workflow versions get", "workflow.version.get", "workflow_uuid version", false},
	{"workflow versions restore", "workflow.version.restore", "workflow_uuid version", false},
	{"knowledge-base references", "knowledge.base.references", "kb_uuid", false},
	{"workflow table list", "workflow.table.list", "", false},
	{"workflow table get", "workflow.table.get", "table_uuid", false},
	{"workflow table create", "workflow.table.create", "", false},
	{"workflow table update", "workflow.table.update", "table_uuid", false},
	{"workflow table delete", "workflow.table.delete", "table_uuid", false},
	{"workflow table rows list", "workflow.table.row.list", "table_uuid", false},
	{"workflow table rows add", "workflow.table.row.add", "table_uuid", false},
	{"workflow table rows update", "workflow.table.row.update", "table_uuid", false},
	{"workflow table rows delete", "workflow.table.row.delete", "table_uuid", false},
	{"schedule list", "schedule.list", "", false},
	{"schedule get", "schedule.get", "schedule_uuid", false},
	{"schedule preview", "schedule.preview", "", false},
	{"schedule create", "schedule.create", "", false},
	{"schedule update", "schedule.update", "schedule_uuid", false},
	{"schedule pause", "schedule.pause", "schedule_uuid", false},
	{"schedule resume", "schedule.resume", "schedule_uuid", false},
	{"schedule trigger", "schedule.trigger", "schedule_uuid", false},
	{"schedule archive", "schedule.archive", "schedule_uuid", false},
	{"schedule delete", "schedule.delete", "schedule_uuid", false},
	{"schedule runs", "schedule.runs", "schedule_uuid", false},
	{"schedule runs cancel", "schedule.run_cancel", "schedule_uuid run_uuid", false},
	{"agent list", "agent.list", "", false},
	{"agent get", "agent.get", "agent_uuid", false},
	{"agent create", "agent.create", "", false},
	{"agent update", "agent.update", "agent_uuid", false},
	{"agent delete", "agent.delete", "agent_uuid", false},
	{"agent metadata", "agent.metadata", "", false},
	{"agent runs list", "agent.runs.list", "processor_id", false},
	{"agent runs events", "agent.runs.events", "processor_id run_id", false},
	{"agent debug", "agent.debug.stream", "agent_uuid", true},
	{"plugin permissions get", "plugin.permissions.get", "author plugin_name", false},
	{"plugin search", "plugin.marketplace.search", "query", false},
	{"plugin readme", "plugin.readme", "author plugin_name", false},
	{"plugin webhooks", "plugin.webhooks", "author plugin_name", false},
	{"plugin debug-info", "plugin.debug_info", "", false},
	{"plugin config-file delete", "plugin.config_file.delete", "file_key", false},
	{"plugin github releases", "plugin.github.releases", "repo_url", false},
	{"plugin github refs", "plugin.github.refs", "repo_url", false},
	{"plugin github assets", "plugin.github.assets", "owner repo", false},
	{"plugin page-action", "plugin.page_action", "author plugin_name page_id endpoint", false},
	{"bot routes preview", "bot.routes.preview", "bot_uuid", false},
	{"bot routes status", "bot.routes.status", "bot_uuid", false},
	{"bot upgrade list", "bot.upgrade.checks", "", false},
	{"bot upgrade action", "bot.upgrade.action", "item_id action", false},
	{"bot upgrade confirm", "bot.upgrade.confirm", "item_id", false},
	{"bot upgrade confirm-all", "bot.upgrade.confirm", "", false},
	{"bot message send", "bot.message.send", "bot_uuid", false},
	{"bot message test", "bot.message.test", "bot_uuid", false},
	{"bot logs", "bot.logs", "bot_uuid", false},
	{"bot runtime", "bot.runtime.get", "bot_uuid", false},
	{"bot admins list", "bot.admins.list", "bot_uuid", false},
	{"bot admins add", "bot.admins.add", "bot_uuid", false},
	{"bot admins delete", "bot.admins.delete", "bot_uuid", false},
	{"bot group-filter preview", "bot.group_filter.preview", "bot_uuid", false},
	{"bot group-filter apply", "bot.group_filter.apply", "bot_uuid", false},
	{"monitoring overview", "monitoring.overview", "", false},
	{"monitoring executions", "monitoring.executions", "", false},
	{"monitoring execution", "monitoring.execution.detail", "execution_id", false},
	{"monitoring tokens", "monitoring.tokens", "", false},
	{"monitoring inflight", "monitoring.inflight", "", false},
	{"monitoring feedback list", "monitoring.feedback.list", "", false},
	{"monitoring feedback stats", "monitoring.feedback.stats", "", false},
	{"monitoring session analysis", "monitoring.session.analysis", "session_id", false},
	{"monitoring session reset", "monitoring.session.reset", "bot_id session_id", false},
	{"pipeline metadata", "pipeline.metadata", "", false},
	{"pipeline defaults", "pipeline.defaults", "", false},
	{"pipeline chat history", "pipeline.chat.history", "pipeline_uuid session_type", false},
	{"pipeline chat reset", "pipeline.chat.reset", "pipeline_uuid session_type", false},
	{"pipeline chat connections", "pipeline.chat.connections", "pipeline_uuid", false},
	{"pipeline chat broadcast", "pipeline.chat.broadcast", "pipeline_uuid", false},
	{"pipeline migration preview", "pipeline.migration.preview", "", false},
	{"pipeline migration execute", "pipeline.migration.execute", "", false},
	{"model default get", "model.llm.default.get", "", false},
	{"model starred get", "model.llm.starred.get", "", false},
	{"model starred set", "model.llm.starred.set", "model_uuid", false},
	{"provider models count", "provider.models.count", "provider_uuid", false},
	{"provider codex start", "provider.codex.start", "provider", false},
	{"provider codex poll", "provider.codex.poll", "provider authorization_id", false},
	{"provider codex status", "provider.codex.status", "provider", false},
	{"provider codex cancel", "provider.codex.cancel", "provider authorization_id", false},
	{"provider codex disconnect", "provider.codex.disconnect", "provider", false},
	{"skill directory scan", "skill.directory.scan", "path", false},
	{"skill directory import", "skill.directory.import", "path", false},
	{"skill reload", "skill.reload", "", false},
	{"skill package get", "skill.package.get", "skill_name", false},
	{"skill github preview", "skill.github.preview", "", false},
	{"mcp-server runtime", "mcp.server.runtime", "server_name", false},
	{"adapter list", "adapter.list", "", false},
	{"adapter get", "adapter.get", "adapter_name", false},
	{"requester list", "requester.list", "", false},
	{"requester get", "requester.get", "requester_name", false},
	{"tool list", "tool.list", "", false},
	{"tool get", "tool.get", "tool_name", false},
	{"extension list", "extension.list", "", false},
	{"api-key list", "api_key.list", "", false},
	{"api-key get", "api_key.get", "key_id", false},
	{"api-key create", "api_key.create", "", false},
	{"api-key update", "api_key.update", "key_id", false},
	{"api-key delete", "api_key.delete", "key_id", false},
	{"webhook list", "webhook.list", "", false},
	{"webhook get", "webhook.get", "webhook_id", false},
	{"webhook create", "webhook.create", "", false},
	{"webhook update", "webhook.update", "webhook_id", false},
	{"webhook delete", "webhook.delete", "webhook_id", false},
	{"settings governance get", "settings.governance.get", "", false},
	{"settings governance update", "settings.governance.update", "", false},
	{"settings operation-logs list", "settings.operation_logs.list", "", false},
	{"settings operation-logs filters", "settings.operation_logs.filters", "", false},
	{"settings operation-logs export", "settings.operation_logs.export", "", false},
	{"workspace current", "workspace.current", "", false},
	{"workspace get", "workspace.get", "", false},
	{"workspace language get", "workspace.language.get", "", false},
	{"workspace language update", "workspace.language.update", "language", false},
	{"workspace member list", "workspace.member.list", "", false},
	{"workspace member update", "workspace.member.update", "account_uuid", false},
	{"workspace member remove", "workspace.member.remove", "account_uuid", false},
	{"workspace invitation create", "workspace.invitation.create", "", false},
	{"workspace invitation list", "workspace.invitation.list", "", false},
	{"workspace invitation revoke", "workspace.invitation.revoke", "invitation_uuid", false},
	{"assistant list", "assistant.list", "", false},
	{"assistant get", "assistant.get", "conversation_id", false},
	{"assistant create", "assistant.create", "", false},
	{"assistant turn", "assistant.turn", "conversation_id", false},
	{"assistant run", "assistant.run.start", "conversation_id", false},
	{"assistant stream", "assistant.stream", "conversation_id", true},
	{"assistant stop", "assistant.stop", "conversation_id", false},
	{"stats", "stats.basic", "", false},
	{"system storage-analysis", "system.storage.analysis", "", false},
	{"system model-availability", "system.model.availability", "", false},
	{"system model-recommended", "system.model.recommended", "", false},
	{"system plugin-status", "system.plugin.status", "", false},
}

func operationCommands() []operationCommand {
	commands := append([]operationCommand(nil), friendlyOperations...)
	for _, platform := range []string{"dingtalk", "lark", "qqofficial", "slack", "wecombot", "weixin"} {
		for _, action := range []string{"start", "status", "cancel"} {
			arguments := "session_id"
			if action == "start" {
				arguments = ""
			}
			commands = append(commands, operationCommand{"bot setup " + platform + " " + action, "platform.setup." + platform + "." + action, arguments, false})
		}
	}
	for _, kind := range []string{"messages", "sessions", "errors", "llm-calls", "embedding-calls", "feedback"} {
		commands = append(commands, operationCommand{"monitoring export " + kind, "monitoring.export." + strings.ReplaceAll(kind, "-", "_"), "", false})
	}
	return commands
}

func commandGroup(root *cobra.Command, path []string) *cobra.Command {
	for _, name := range path {
		var next *cobra.Command
		for _, child := range root.Commands() {
			if child.Name() == name {
				next = child
				break
			}
		}
		if next == nil {
			next = &cobra.Command{Use: name, Short: i18n.T("Manage ") + name, Args: cobra.NoArgs}
			root.AddCommand(next)
		}
		root = next
	}
	return root
}

type operationOutput struct {
	destination string
	file        *os.File
}

func (out *operationOutput) open() (*os.File, error) {
	if out.file == nil {
		file, err := os.CreateTemp(filepath.Dir(out.destination), ".lbctl-output-*")
		if err != nil {
			return nil, result.New("input", i18n.T("Unable to save decoded file"))
		}
		out.file = file
	}
	return out.file, nil
}

func (out *operationOutput) cleanup() {
	if out.file != nil {
		out.file.Close()
		os.Remove(out.file.Name())
	}
}

func (out *operationOutput) save(ctx context.Context, write func(*os.File) (int64, error), metadata map[string]any) (map[string]any, error) {
	saveError := func() error { return result.New("input", i18n.T("Unable to save decoded file")) }
	file, err := out.open()
	if err != nil {
		return nil, err
	}
	if _, err := file.Seek(0, 0); err != nil {
		return nil, saveError()
	}
	n, err := write(file)
	if err != nil {
		if typed, ok := err.(*result.Error); ok {
			return nil, typed
		}
		return nil, saveError()
	}
	if file.Truncate(n) != nil || file.Sync() != nil || file.Close() != nil {
		return nil, saveError()
	}
	if err := ctx.Err(); err != nil {
		if err == context.DeadlineExceeded {
			return nil, result.New("network", i18n.T("Request timed out"))
		}
		return nil, result.New("network", i18n.T("Request cancelled"))
	}
	if os.Rename(file.Name(), out.destination) != nil {
		return nil, saveError()
	}
	metadata["file"], metadata["bytes"] = out.destination, n
	return metadata, nil
}

func newArtifactCollectCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var manifest, directory string
	command := &cobra.Command{Use: "collect", Short: i18n.T("Collect explicitly listed Artifacts into a directory"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := loadRequestBody(cmd.Context(), manifest, flags.apiKeyStdin, deps.In)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.ArtifactCollect(cmd.Context(), body, directory, connectionOptions(flags))
			})
		},
	}
	command.Flags().StringVar(&manifest, "manifest", "", i18n.T("Artifact ID manifest JSON/YAML file (- reads stdin)"))
	command.Flags().StringVar(&directory, "dir", "", i18n.T("Output directory for verified Artifact files"))
	_ = command.MarkFlagRequired("manifest")
	_ = command.MarkFlagRequired("dir")
	return command
}

func addOperationCommands(root *cobra.Command, service *app.Service, deps Dependencies, flags *globalFlags) {
	commandGroup(root, []string{"workspace"}).AddCommand(&cobra.Command{
		Use: "list", Short: i18n.T("List Workspace names and IDs (member session required)"),
		Long:    i18n.T("List Workspace names and IDs using a member session. Sign in with lbctl auth login. An API key alone is insufficient."),
		Example: "  lbctl --context team workspace list\n  lbctl context update team --expect-workspace <uuid>",
		Args:    cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.MemberWorkspaces(cmd.Context(), connectionOptions(flags))
			})
		},
	})
	commandGroup(root, []string{"artifact"}).AddCommand(newArtifactCollectCommand(service, deps, flags))
	op := commandGroup(root, []string{"op"})
	op.Short = i18n.T("Inspect and run Core operations")
	var domain, search string
	list := &cobra.Command{Use: "list", Short: i18n.T("List operations available to the current identity"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			session, err := service.OpenOperations(cmd.Context(), connectionOptions(flags), false)
			if err != nil {
				return app.Result{}, err
			}
			value, err := session.Client.OperationList(cmd.Context(), session.Target, domain, search)
			return session.Result(value), err
		})
	}}
	list.Flags().StringVar(&domain, "domain", "", i18n.T("Filter by operation domain"))
	list.Flags().StringVar(&search, "search", "", i18n.T("Search operation descriptions"))
	op.AddCommand(list)
	op.AddCommand(&cobra.Command{Use: "describe <id>", Short: i18n.T("Show operation risks, permissions and input/output schema"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			if err := api.ValidateOperationID(args[0]); err != nil {
				return app.Result{}, err
			}
			session, err := service.OpenOperations(cmd.Context(), connectionOptions(flags), false)
			if err != nil {
				return app.Result{}, err
			}
			value, err := session.Client.OperationDescribe(cmd.Context(), session.Target, args[0])
			return session.Result(value), err
		})
	}})
	for _, mode := range []string{"call", "stream"} {
		addOperationCommand(op, operationCommand{mode, "", "id", mode == "stream"}, service, deps, flags)
	}
	for _, spec := range operationCommands() {
		parts := strings.Fields(spec.path)
		parent := commandGroup(root, parts[:len(parts)-1])
		spec.path = parts[len(parts)-1]
		addOperationCommand(parent, spec, service, deps, flags)
	}
	addPermissionCommand(root, service, deps, flags)
	addAgentRunWatch(root, service, deps, flags)
	addAssistantChat(root, service, deps, flags)
	addCodexLogin(root, service, deps, flags)
	addBotRouteBind(root, service, deps, flags)
	addOperationUploads(root, service, deps, flags)
}

func readTerminalLine(ctx context.Context, reader *bufio.Reader) (string, error) {
	if ctx.Done() == nil {
		return reader.ReadString('\n')
	}
	type answer struct {
		line string
		err  error
	}
	// A terminal read can outlast SIGINT on both Unix and Windows. The CLI
	// owns stdin until exit. Only one read is in flight, and it never writes output.
	done := make(chan answer, 1)
	go func() {
		line, err := reader.ReadString('\n')
		done <- answer{line, err}
	}()
	select {
	case <-ctx.Done():
		return "", result.New("network", i18n.T("Request cancelled"))
	case reply := <-done:
		if ctx.Err() != nil {
			return "", result.New("network", i18n.T("Request cancelled"))
		}
		return reply.line, reply.err
	}
}

func confirmOperation(deps Dependencies, yes bool, stdinUsed bool) error {
	return confirmOperationContext(context.Background(), deps, yes, stdinUsed)
}

func confirmOperationContext(ctx context.Context, deps Dependencies, yes bool, stdinUsed bool) error {
	if yes {
		return nil
	}
	file, ok := deps.In.(*os.File)
	if !ok || stdinUsed {
		return result.New("precondition", i18n.T("Writes require --yes; non-interactive mode does not prompt"))
	}
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return result.New("precondition", i18n.T("Writes require --yes"))
	}
	fmt.Fprint(deps.Err, i18n.T("Confirm this write operation? [y/N] "))
	answer, err := readTerminalLine(ctx, bufio.NewReader(file))
	if ctx.Err() != nil {
		return result.New("network", i18n.T("Request cancelled"))
	}
	if err != nil || (strings.TrimSpace(strings.ToLower(answer)) != "y" && strings.TrimSpace(strings.ToLower(answer)) != "yes") {
		return result.New("precondition", i18n.T("Operation unconfirmed"))
	}
	return nil
}

// Core returns the test's execution status inside a successful HTTP response.
func workflowTestResult(session *app.OperationSession, workflow string, value any, callErr error) (app.Result, error) {
	out := session.Result(value)
	if callErr != nil {
		if result.AsError(callErr).Kind != "network" {
			return out, callErr
		}
		failure := *result.AsError(callErr)
		failure.Kind, failure.Type = "result_unknown", "result_unknown"
		failure.Message = i18n.T("The workflow test outcome is unknown. Check recent executions before running another test")
		callErr = &failure
	} else {
		receipt, ok := value.(map[string]any)
		if !ok {
			out.Data = nil
		}
		execution, _ := receipt["execution_uuid"].(string)
		status, _ := receipt["status"].(string)
		switch {
		case !executionReceiptID(execution) || strings.TrimSpace(status) == "":
			callErr = result.New("incompatible", i18n.T("Invalid workflow test receipt"))
		case status == "completed":
			return out, nil
		case status == "failed":
			callErr = result.New("server", i18n.T("Workflow test failed"))
		default:
			callErr = result.New("result_unknown", i18n.T("Core has not confirmed a terminal workflow test result"))
		}
	}
	if executionReceiptID(workflow) &&
		(session.Target.APIKey == "" || !strings.Contains(workflow, session.Target.APIKey)) &&
		(session.Target.UserToken == "" || !strings.Contains(workflow, session.Target.UserToken)) {
		out.Meta["workflow_uuid"] = workflow
	}
	return out, callErr
}

func executionReceiptID(id string) bool {
	return api.ValidateResourceID(id) == nil && !strings.HasPrefix(id, "-") && !strings.Contains(id, "***")
}

// A command processor returns its business result inside the completed SSE frame.
func failedDebugCommandRun(event any) (string, bool) {
	frame, _ := event.(map[string]any)
	if frame["kind"] != "completed" {
		return "", false
	}
	receipt, _ := frame["data"].(map[string]any)
	command, _ := receipt["command"].(string)
	if command == "" || receipt["status"] != "failed" {
		return "", false
	}
	id, _ := receipt["run_id"].(string)
	if !executionReceiptID(id) {
		return "", true
	}
	return id, true
}

func addOperationCommand(parent *cobra.Command, spec operationCommand, service *app.Service, deps Dependencies, flags *globalFlags) {
	var decodeField, destination string
	var file, message string
	var workflows []string
	var attachmentPaths []string
	var yes, keyStdout, linkStdout bool
	fields := strings.Fields(spec.arguments)
	use := spec.path
	for _, field := range fields {
		use += " <" + field + ">"
	}
	cmd := &cobra.Command{Use: use, Short: i18n.T("Call ") + spec.id, Args: cobra.ExactArgs(len(fields))}
	if spec.id != "" {
		details := friendlyOperationDetails[spec.id]
		cmd.Long = cmd.Short
		if details.fields != "" {
			cmd.Long += i18n.T(". --file accepts an operation input object; positional arguments fill matching fields.\nInput fields: ") + details.fields
		}
	}
	if strings.HasPrefix(spec.id, "monitoring.") && strings.Contains(" "+friendlyOperationDetails[spec.id].fields+" ", " pipeline_ids ") {
		cmd.Flags().StringArrayVar(&workflows, "workflow", nil, i18n.T("Filter by workflow; repeatable"))
	}
	cmd.Flags().StringVar(&file, "file", "", i18n.T("Operation input JSON/YAML object; - reads stdin; see op describe for fields"))
	cmd.Flags().BoolVar(&yes, "yes", false, i18n.T("Confirm write"))
	if spec.id == "api_key.create" {
		cmd.Long += "\n" + i18n.T("Core returns the new key once. To capture it at creation, use --key-stdout --yes.")
		cmd.Flags().BoolVar(&keyStdout, "key-stdout", false, i18n.T("Print only the newly created API key to stdout (requires --yes)"))
	}
	if spec.id == "workspace.invitation.create" {
		cmd.Long += "\n" + i18n.T("When email delivery needs manual handoff, an interactive terminal displays the invitation link once. For scripts, use --link-stdout --yes when creating the invitation.")
		cmd.Flags().BoolVar(&linkStdout, "link-stdout", false, i18n.T("Print only the newly created invitation link to stdout (requires --yes)"))
	}
	if spec.id == "agent.debug.stream" {
		cmd.Flags().StringVar(&message, "message", "", i18n.T("Agent debug message text"))
		cmd.Flags().StringArrayVar(&attachmentPaths, "attach", nil, i18n.T("Local attachment; repeat for more files (10 MiB per file, 20 total references)"))
	}
	if spec.id == "" && !spec.stream {
		cmd.Flags().StringVar(&decodeField, "decode-binary", "", i18n.T("Decode the specified base64 output field to a file"))
		cmd.Flags().StringVarP(&destination, "out-file", "O", "", i18n.T("Decoded output path; use with --decode-binary"))
	}
	if spec.id == "skill.package.get" {
		cmd.Flags().StringVarP(&destination, "out-file", "O", "", i18n.T("Save Skill package to a ZIP file, replacing an existing file"))
	}
	if spec.stream && spec.id == "" {
		_ = cmd.MarkFlagRequired("file")
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var inviteLink string
		var manualHandoff bool
		out, isFile := deps.Out.(*os.File)
		interactiveInvite := spec.id == "workspace.invitation.create" && !linkStdout && !flags.outputSet &&
			inputTTY(deps) && isFile && term.IsTerminal(int(out.Fd()))
		call := func() (app.Result, error) {
			outputField := decodeField
			if spec.id == "skill.package.get" && destination != "" {
				outputField = "content"
			}
			if (outputField == "") != (destination == "") {
				return app.Result{}, result.New("input", i18n.T("--decode-binary and -O must be used together"))
			}
			identifier := spec.id
			if identifier == "" {
				identifier = args[0]
			}
			if err := api.ValidateOperationID(identifier); err != nil {
				return app.Result{}, err
			}
			body := map[string]any{}
			if spec.id == "agent.debug.stream" {
				if cmd.Flags().Changed("message") && cmd.Flags().Changed("file") {
					return app.Result{}, result.New("input", i18n.T("Provide exactly one --message or --file"))
				}
				if cmd.Flags().Changed("message") {
					if strings.TrimSpace(message) == "" {
						return app.Result{}, result.New("input", i18n.T("message must not be empty"))
					}
					body["payload"] = map[string]any{"text": message}
				} else if file == "" {
					return app.Result{}, result.New("input", i18n.T("Provide exactly one --message or --file"))
				}
			}
			if file != "" {
				var err error
				if api.KnowledgeDocumentWrite(identifier) {
					body, err = loadDocumentRequest(cmd.Context(), file, flags, deps)
				} else {
					body, err = loadRequestBody(cmd.Context(), file, flags.apiKeyStdin, deps.In)
				}
				if err != nil {
					return app.Result{}, err
				}
			}
			if spec.id == "knowledge.base.references" {
				for _, field := range []string{"limit", "offset"} {
					if !cmd.Flags().Changed(field) {
						continue
					}
					if _, exists := body[field]; exists {
						return app.Result{}, result.New("input", fmt.Sprintf(i18n.T("Specify %s either as a flag or in --file"), field))
					}
					value, _ := cmd.Flags().GetInt64(field)
					if value < 0 || field == "limit" && (value < 1 || value > 200) {
						return app.Result{}, result.New("input", i18n.T("Reference limit must be 1..200 and offset must be non-negative"))
					}
					body[field] = value
				}
			}
			if len(workflows) > 0 {
				if _, exists := body["pipeline_ids"]; exists {
					return app.Result{}, result.New("input", i18n.T("Choose --workflow or pipeline_ids in --file"))
				}
				body["pipeline_ids"] = workflows
			}
			if spec.id == "bot.upgrade.confirm" && spec.path == "confirm-all" {
				if len(body) != 0 {
					return app.Result{}, result.New("input", i18n.T("Confirm-all takes no input fields"))
				}
				body["item_id"] = nil
			}
			if spec.id != "" {
				for index, field := range fields {
					var argument any = args[index]
					if field == "version" && strings.HasPrefix(spec.id, "workflow.version.") {
						version, err := strconv.ParseInt(args[index], 10, 64)
						if err != nil || version < 1 {
							return app.Result{}, result.New("input", i18n.T("Version must be a positive integer"))
						}
						argument = json.Number(strconv.FormatInt(version, 10))
						if number, ok := body[field].(int); ok {
							body[field] = json.Number(strconv.Itoa(number))
						}
					}
					if value, exists := body[field]; exists && value != argument {
						return app.Result{}, result.New("input", i18n.T("Request body does not match positional argument: ")+field)
					}
					body[field] = argument
				}
			}
			attachments, err := prepareDebugAttachments(body, attachmentPaths)
			if err != nil {
				return app.Result{}, err
			}
			defer attachments.close()
			var beforeDebug any
			if len(attachments) > 0 {
				beforeDebug = attachments.report("not_started")
			}
			session, err := service.OpenOperations(cmd.Context(), connectionOptions(flags), spec.stream)
			if err != nil {
				return app.Result{Data: beforeDebug}, err
			}
			var description map[string]any
			if spec.id != "" {
				description = friendlyOperationDetails[identifier].description()
			} else {
				description, err = session.Client.OperationDescribe(cmd.Context(), session.Target, identifier)
				if err != nil && result.AsError(err).HTTPStatus == 404 {
					if details, known := friendlyOperationDetails[identifier]; known {
						description, err = details.description(), nil
					}
				}
				if err != nil {
					return session.Result(nil), err
				}
			}
			streaming, _ := description["streaming"].(bool)
			if streaming != spec.stream {
				return session.Result(nil), result.New("input", i18n.T("Operation execution mode mismatch; use op call or op stream"))
			}
			if err := session.Authorize(description); err != nil {
				return session.Result(beforeDebug), err
			}
			if len(attachments) > 0 {
				for _, permission := range []string{"resource.manage", "resource.view"} {
					if err := session.Authorize(map[string]any{"permission": permission}); err != nil {
						return session.Result(beforeDebug), err
					}
				}
			}
			if spec.id == "skill.package.get" && destination != "" {
				out := operationOutput{destination: destination}
				defer out.cleanup()
				pkg, err := session.Client.SkillPackageExport(cmd.Context(), session.Target, body, out.open)
				if err != nil {
					return session.Result(nil), err
				}
				saved, err := out.save(cmd.Context(), func(f *os.File) (int64, error) { return pkg.WriteTo(f) }, pkg.Metadata)
				return session.Result(saved), err
			}
			if app.OperationWrites(description) {
				if err := confirmOperation(deps, yes, file == "-" || flags.apiKeyStdin); err != nil {
					return session.Result(beforeDebug), err
				}
			}
			if spec.stream {
				if len(attachments) > 0 {
					if err := attachments.upload(cmd.Context(), session, body["payload"].(map[string]any)); err != nil {
						return session.Result(beforeDebug), err
					}
					if cmd.Context().Err() != nil {
						return session.Result(beforeDebug), result.New("network", i18n.T("Request cancelled"))
					}
				}
				var commandFailed bool
				var failedRunID string
				err = session.Client.OperationStream(cmd.Context(), session.Target, identifier, body, func(event any) error {
					if spec.id == "agent.debug.stream" && !commandFailed {
						failedRunID, commandFailed = failedDebugCommandRun(event)
					}
					if flags.output == "yaml" || flags.output == "yml" {
						fmt.Fprintln(deps.Out, "---")
					}
					return emitCommand(deps, flags, session.Result(event), nil)
				})
				if flags.output == "yaml" || flags.output == "yml" {
					fmt.Fprintln(deps.Out, "---")
				}
				if err == nil && commandFailed {
					err = result.New("server", i18n.T("The command processor reported a failed run"))
				}
				data := map[string]any{"completed": err == nil}
				if len(attachments) > 0 {
					status := "completed"
					if err != nil {
						status = debugFailureStatus(err)
					}
					data = attachments.report(status)
				}
				if failedRunID != "" {
					data["run_id"] = failedRunID
				}
				return session.Result(data), err
			}
			value, err := session.Client.OperationCall(cmd.Context(), session.Target, identifier, body)
			if created, ok := value.(map[string]any); ok && identifier == "api_key.create" && !keyStdout {
				if _, present := created["key"]; present {
					created["key"] = redact.Mask
				}
			}
			if created, ok := value.(map[string]any); ok && identifier == "workspace.invitation.create" {
				inviteLink, manualHandoff = prepareInvitationReceipt(created, err == nil && linkStdout, err == nil && interactiveInvite)
				if manualHandoff && inviteLink == "" {
					return session.Result(created), result.New("incompatible", i18n.T("The invitation link is unavailable. Check the invitation list before creating another invitation."))
				}
			}
			if spec.id == "workflow.test" {
				return workflowTestResult(session, args[0], value, err)
			}
			if err != nil && strings.HasPrefix(identifier, "bot.upgrade.") && result.AsError(err).HTTPStatus == 404 {
				return session.Result(nil), result.New("incompatible", i18n.T("This Core does not provide message upgrade checks"))
			}
			if err == nil && identifier == "plugin.permissions.get" {
				if permissions, ok := value.(map[string]any); ok && permissions["pending_confirmation"] == true {
					permissions["approval"] = session.PluginApprovalHint()
				}
			}
			if err == nil && outputField != "" {
				object, _ := value.(map[string]any)
				encoded, ok := object[outputField].(string)
				if !ok {
					return session.Result(nil), result.New("input", i18n.T("Output does not contain the specified base64 field"))
				}
				decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
				if decodeErr != nil {
					return session.Result(nil), result.New("incompatible", i18n.T("Output field is not valid base64"))
				}
				out := operationOutput{destination: destination}
				defer out.cleanup()
				value, err = out.save(cmd.Context(), func(f *os.File) (int64, error) {
					n, err := f.Write(decoded)
					return int64(n), err
				}, map[string]any{})
			}
			return session.Result(value), err
		}
		diagnostics := deps
		diagnostics.Out = deps.Err
		if !keyStdout && !linkStdout {
			err := emitCall(deps, flags, call)
			if err == nil && flags.exitCode == 0 && manualHandoff {
				if _, writeErr := fmt.Fprintf(deps.Out, "%s\n%s\n", i18n.T("Share this one-time link privately with the recipient."), inviteLink); writeErr != nil {
					return emitCommand(diagnostics, flags, app.Result{}, result.New("internal", i18n.T("Could not write the invitation link. Check the invitation list before creating another invitation.")))
				}
			}
			return err
		}
		if !yes || flags.outputSet {
			if linkStdout {
				return emitCommand(diagnostics, flags, app.Result{}, result.New("input", i18n.T("--link-stdout requires --yes and cannot be combined with --output")))
			}
			return emitCommand(diagnostics, flags, app.Result{}, result.New("input", i18n.T("--key-stdout requires --yes and cannot be combined with --output")))
		}
		value, err := call()
		if err == nil {
			secret := inviteLink
			unavailable := i18n.T("The invitation link is unavailable. Check the invitation list before creating another invitation.")
			writeFailure := i18n.T("Could not write the invitation link. Check the invitation list before creating another invitation.")
			if keyStdout {
				created, _ := value.Data.(map[string]any)
				key, _ := created["key"].(string)
				if created["secret_available"] == true && issuedAPIKey.MatchString(key) {
					secret = key
				}
				unavailable = i18n.T("The new API key is unavailable. Check the key list before creating another key.")
				writeFailure = i18n.T("Could not write the newly created API key. Check the key list before creating another key.")
			}
			if secret == "" {
				err = result.New("incompatible", unavailable)
			} else if _, writeErr := fmt.Fprintln(deps.Out, secret); writeErr != nil {
				err = result.New("internal", writeFailure)
			}
		}
		if err != nil {
			return emitCommand(diagnostics, flags, app.Result{Meta: value.Meta}, err)
		}
		return nil
	}
	if spec.id != "" && !app.OperationWrites(friendlyOperationDetails[spec.id].description()) {
		_ = cmd.Flags().MarkHidden("yes")
		cmd.Long += "\n" + i18n.T("Reads data without changing Core resources.")
	} else if spec.id == "" {
		cmd.Short = i18n.T("Call an operation by ID. May write to Core")
		if spec.stream {
			cmd.Short = i18n.T("Stream an operation by ID. May write to Core")
		}
		cmd.Long = cmd.Short + "\n" + i18n.T("Run lbctl op describe <id> to check permissions and side effects before confirming a write.")
	}
	if spec.id == "knowledge.base.references" {
		cmd.Short = i18n.T("Find saved references to a knowledge base")
		cmd.Long += "\n" + i18n.T("Covers saved Chat and Agent settings, Workflow knowledge and Agent nodes, and Bot event routes to those resources. Runtime and plugin-selected targets may differ. Use next_offset for the next page.")
		cmd.Example = "  lbctl knowledge-base references <kb_uuid> --limit 25 -o json"
		cmd.Flags().Int64("limit", 50, i18n.T("Maximum references per page (1..200)"))
		cmd.Flags().Int64("offset", 0, i18n.T("Number of reference rows to skip"))
	}
	parent.AddCommand(cmd)
}

func prepareInvitationReceipt(created map[string]any, explicit, interactive bool) (link string, manual bool) {
	delivery, _ := created["delivery"].(map[string]any)
	manual = interactive && (delivery["status"] == "link_only" || delivery["status"] == "failed")
	if explicit || manual {
		link = issuedInvitationLink(created)
	}
	for _, field := range []string{"link", "token"} {
		if _, exists := created[field]; exists {
			created[field] = redact.Mask
		}
	}
	return link, manual
}

// The invitation secret is issued in the URL fragment. Preserve Core's public
// origin and path prefix, which may differ from the CLI's API endpoint.
func issuedInvitationLink(created map[string]any) string {
	link, _ := created["link"].(string)
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		!strings.HasSuffix(u.EscapedPath(), "/invitations/accept") || strings.IndexFunc(link, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return ""
	}
	fragment, err := url.ParseQuery(u.EscapedFragment())
	tokens := fragment["token"]
	if err != nil || len(fragment) != 1 || len(tokens) != 1 || tokens[0] == "" || tokens[0] == redact.Mask || tokens[0] == "***" {
		return ""
	}
	if token, exists := created["token"]; exists && token != tokens[0] {
		return ""
	}
	return link
}
