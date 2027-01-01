package command

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/edge"
	"github.com/langbot-app/langbot-cli/internal/output"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
)

// RunEnvironment deliberately treats even an empty marker as restricted. A
// missing or expired token must never cause a management credential lookup.
func RunEnvironment(lookup func(string) (string, bool)) bool {
	for _, k := range []string{"LBCTL_RUN_TOKEN", "LBCTL_RUN_ID", "LBCTL_RUN_URL", "LBCTL_RUN_DIR", "LBCTL_RUN_SKILL"} {
		if _, ok := lookup(k); ok {
			return true
		}
	}
	return false
}

// Build a separate command tree before context selection, shell completions,
// telemetry, first-run notices and management service construction.
func ExecuteRun(ctx context.Context, args []string, deps Dependencies) int {
	deps = normalizeDependencies(deps)
	flags := &globalFlags{output: "json", outputSet: true, commandPath: "run"}
	root := &cobra.Command{Use: "lbctl", SilenceUsage: true, SilenceErrors: true}
	root.SetOut(deps.Out)
	root.SetErr(deps.Err)
	root.SetArgs(args)
	root.PersistentFlags().StringVar(&flags.language, "lang", "", "Output language")
	root.PersistentFlags().StringVarP(&flags.output, "output", "o", "json", "Output format: json or yaml")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		flags.commandPath = commandPath(cmd)
		if _, err := output.NormalizeFormat(flags.output); err != nil {
			return result.New("input", "Expected json or yaml")
		}
		return nil
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(newRunCommand(deps, flags), newSchemaCommand(deps, flags))
	if len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		return emit(deps, flags, app.Result{}, result.New("input", "Run credentials allow only lbctl run operations. See lbctl run --help"))
	}
	if _, err := root.ExecuteContextC(ctx); err != nil {
		var typed *result.Error
		if !errors.As(err, &typed) {
			err = result.New("input", "Run credentials allow only lbctl run operations. See lbctl run --help")
		}
		return emit(deps, flags, app.Result{}, err)
	}
	return flags.exitCode
}

func runtimeFlagAllowed(path, flag string) bool {
	if flag == "lang" || flag == "output" {
		return true
	}
	switch {
	case path == "runtime.pair" || path == "setup":
		return flag == "endpoint"
	case path == "runtime":
		return flag == "timeout" || flag == "endpoint" || flag == "api-key-stdin"
	case strings.HasPrefix(path, "runtime.") || path == "run" || strings.HasPrefix(path, "run."):
		return false
	default:
		return true
	}
}

func newRuntimeCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var policy, id, workspace, spec string
	var once, yes bool
	runtime := &cobra.Command{Use: "runtime", Short: "Connect a locally trusted Coding Agent to Core", Args: cobra.NoArgs,
		Example: "lbctl runtime --runtime-id desk --policy policy.json --endpoint https://core.example --api-key-stdin",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !flags.apiKeyStdin || !flags.endpointSet || flags.configSet || flags.contextSet || flags.asMember || id == "" || policy == "" {
				return result.New("input", "Supply --runtime-id, --policy, --endpoint and --api-key-stdin without a management context")
			}
			p, err := edge.LoadPolicy(policy)
			if err != nil {
				return err
			}
			key, err := app.RuntimeCredential(cmd.Context(), deps.In, flags.timeout)
			if err != nil {
				return err
			}
			runtime := edge.Runtime{ID: id, URL: flags.endpoint, Key: key, Workspace: workspace, Policy: p, Once: once}
			if err = runtime.Serve(cmd.Context()); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCommand(deps, flags, app.Result{Data: map[string]any{"runtime_id": id, "stopped": true}}, nil)
		}}
	runtime.Flags().StringVar(&policy, "policy", "", "Local JSON policy with root, executables and trusted specs or public keys")
	runtime.Flags().StringVar(&id, "runtime-id", "", "Runtime name in this Workspace")
	runtime.Flags().StringVar(&workspace, "workspace", "", "Require this Workspace UUID")
	runtime.Flags().BoolVar(&once, "once", false, "Exit after one run or connection failure")
	for _, action := range []string{"local", "trust", "revoke"} {
		var name, dir, profile string
		sub := &cobra.Command{Use: action + " <id>", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if flags.apiKeyStdin || flags.contextSet || flags.endpointSet || flags.asMember || flags.configSet || flags.timeoutSet {
					return result.New("input", "Local Runtime commands reject connection flags")
				}
				if action != "local" && cmd.Flags().Changed("profile") {
					if cmd.Flags().Changed("name") || cmd.Flags().Changed("dir") || cmd.Flags().Changed("policy") || cmd.Flags().Changed("spec") {
						return result.New("input", "Select a paired --profile, a native instance or an explicit policy separately")
					}
					data, err := deploy.PairedRuntime(cmd.Context(), deploy.PairOptions{Action: action, Profile: profile, ID: args[0], Yes: yes})
					return emitCommand(deps, flags, app.Result{Data: data}, err)
				}
				if action == "trust" && (cmd.Flags().Changed("policy") || cmd.Flags().Changed("spec")) {
					if policy == "" || cmd.Flags().Changed("name") || cmd.Flags().Changed("dir") {
						return result.New("input", "Use --policy for an explicit file or --name/--dir for native trust")
					}
					data, err := edge.Trust(policy, args[0], spec, yes)
					return emitCommand(deps, flags, app.Result{Data: data}, err)
				}
				id := ""
				if len(args) > 0 {
					id = args[0]
				}
				value, err := service.LocalRuntime(cmd.Context(), name, dir, action, id, yes)
				return emitCommand(deps, flags, value, err)
			}}
		sub.Flags().StringVar(&name, "name", "", "Native instance name")
		sub.Flags().StringVar(&dir, "dir", "", "Native instance directory")
		if action != "local" {
			sub.Flags().StringVar(&profile, "profile", "", "Paired profile instead of the native instance, e.g. default")
			sub.Flags().BoolVar(&yes, "yes", false, "Apply the change after reviewing the preview")
		}
		switch action {
		case "local":
			sub.Use = "local"
			sub.Args = cobra.NoArgs
			sub.Short = "Show locally detected programs and approvals for a native instance"
			sub.Example = "lbctl runtime local -o json"
		case "trust":
			sub.Short = "Review a built-in on a native instance or paired profile, or approve a spec in an explicit policy"
			sub.Example = "lbctl runtime trust opencode\nlbctl runtime trust opencode --yes\nlbctl runtime trust opencode --profile default --yes\nlbctl runtime trust my-agent --spec spec.json --policy policy.json --yes"
			sub.Flags().StringVar(&policy, "policy", "", "Explicit JSON policy instead of the native instance")
			sub.Flags().StringVar(&spec, "spec", "", "Local manifest, requires --policy")
		case "revoke":
			sub.Short = "Remove approval for a built-in on a native instance or paired profile"
			sub.Example = "lbctl runtime revoke opencode --yes\nlbctl runtime revoke opencode --profile default --yes"
		}
		runtime.AddCommand(sub)
	}
	addPairingCommands(runtime, deps, flags)
	return runtime
}

var runCommands = []struct {
	group, action, description string
	mutates                    bool
}{
	{"resources", "list", "List current grants, including output_reply and output_commit", false},
	{"history", "list", "Read authorized conversation history", false},
	{"knowledge", "list", "List authorized knowledge bases", false},
	{"knowledge", "search", "Search an authorized knowledge base", false},
	{"knowledge", "read", "Read a document window", false},
	{"knowledge", "edit", "Apply a versioned document edit", true},
	{"tool", "describe", "Inspect a granted tool and its input schema without calling it", false},
	{"tool", "call", "Call an authorized host tool", true},
	{"workspace", "describe", "Inspect a granted Workspace operation and its input schema without calling it", false},
	{"workspace", "call", "Request a granted Workspace operation", true},
	{"result", "read", "Read a saved result in this run by character offset. Follow next_offset until null", false},
	{"interaction", "request", "Ask the user a question with options", true},
	{"reply", "files", "Use output_reply to send files to the original conversation. Queued files await message completion", true},
	{"skill", "list", "List granted Skills", false},
	{"skill", "read", "Verify and materialize a Skill revision under LBCTL_RUN_DIR", true},
	{"input", "read", "Download an attachment to a new file under LBCTL_RUN_DIR", true},
	{"output", "upload", "Register a temporary output under LBCTL_RUN_DIR. Use data.file.id for a separate reply or commit", true},
	{"output", "commit", "Use output_commit only when asked to publish selected files to the recipient authorized by Core", true},
}

func init() {
	schemaMetaByName["runtime"] = schemaCommandMeta{Mutating: true, RequiresConnection: true, RequiredFlags: map[string]bool{"runtime-id": true, "policy": true, "api-key-stdin": true, "endpoint": true}}
	schemaMetaByName["runtime.trust"] = schemaCommandMeta{Mutating: true}
	schemaMetaByName["runtime.pair"] = schemaCommandMeta{Mutating: true, RequiresConnection: true, RequiredFlags: map[string]bool{"endpoint": true}}
	schemaMetaByName["setup"] = schemaMetaByName["runtime.pair"]
	schemaMetaByName["runtime.connect"] = schemaCommandMeta{Mutating: true, RequiresConnection: true}
	schemaMetaByName["runtime.paired"] = schemaCommandMeta{}
	schemaMetaByName["runtime.unpair"] = schemaCommandMeta{Mutating: true}
	schemaMetaByName["runtime.local"] = schemaCommandMeta{}
	schemaMetaByName["runtime.revoke"] = schemaCommandMeta{Mutating: true}
	for _, op := range runCommands {
		meta := schemaCommandMeta{Mutating: op.mutates, RequiresConnection: true}
		if op.group == "reply" || op.action == "commit" {
			maxFiles := 100
			meta.ArgumentMax = &maxFiles
		}
		if op.group == "input" {
			meta.RequiredFlags = map[string]bool{"dest": true}
		}
		schemaMetaByName["run."+op.group+"."+op.action] = meta
	}
}

func newRunCommand(deps Dependencies, flags *globalFlags) *cobra.Command {
	root := &cobra.Command{Use: "run", Short: "Use only this invocation's short-lived grants", Example: "lbctl run resources list\nlbctl run knowledge search --json '{\"kb_id\":\"KB\",\"query\":\"example\"}'"}
	groups := map[string]*cobra.Command{}
	for _, op := range runCommands {
		parent := groups[op.group]
		if parent == nil {
			parent = &cobra.Command{Use: op.group, Short: "Run-scoped " + op.group + " operations"}
			groups[op.group] = parent
			root.AddCommand(parent)
		}
		var raw, dest, uploadID, mime string
		name := op.group + "." + op.action
		child := &cobra.Command{Use: op.action, Short: op.description, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
			if flags.endpointSet || flags.configSet || flags.contextSet || flags.apiKeyStdin || flags.asMember || flags.timeoutSet {
				return result.New("input", "Run operations reject management credentials")
			}
			get := func(k string) string { v, _ := deps.LookupEnv("LBCTL_RUN_" + k); return v }
			client, err := edge.NewClient(get("URL"), get("ID"), get("TOKEN"), get("DIR"), deps.Transport)
			if err != nil {
				return err
			}
			var value any
			ctx := cmd.Context()
			switch name {
			case "input.read":
				var n int64
				n, err = client.Download(ctx, args[0], dest, 100<<20)
				if err == nil {
					value = map[string]any{"path": dest, "size": n}
				}
			case "output.upload":
				value, err = client.Upload(ctx, args[0], uploadID, mime)
			case "reply.files", "output.commit":
				value, err = client.Call(ctx, name, map[string]any{"file_ids": args})
			case "skill.read":
				value, err = client.Skill(ctx, args[0], get("SKILL"))
			default:
				var body map[string]any
				if raw == "-" {
					data, e := io.ReadAll(io.LimitReader(deps.In, edge.MaxArguments+1))
					if e != nil {
						return result.New("input", "Failed to read run arguments")
					}
					raw = string(data)
				}
				dec := json.NewDecoder(strings.NewReader(raw))
				dec.UseNumber()
				if len(raw) > edge.MaxArguments || !json.Valid([]byte(raw)) || dec.Decode(&body) != nil || body == nil {
					return result.New("input", "--json requires an object of at most 256 KiB")
				}
				if op.action == "describe" {
					field := "name"
					if op.group == "workspace" {
						field = "operation_id"
					}
					id, _ := body[field].(string)
					if len(body) != 1 || strings.TrimSpace(id) == "" {
						return result.New("input", "Expected only a non-empty "+field+" in --json")
					}
				}
				value, err = client.Call(ctx, name, body)
			}
			return emitCommand(deps, flags, app.Result{Data: value}, err)
		}}
		child.Example = runExamples[name]
		switch name {
		case "input.read":
			child.Use += " <ref>"
			child.Args = cobra.ExactArgs(1)
			child.Flags().StringVar(&dest, "dest", "", "New relative destination")
			_ = child.MarkFlagRequired("dest")
		case "output.upload":
			child.Use += " <file>"
			child.Args = cobra.ExactArgs(1)
			child.Flags().StringVar(&uploadID, "upload-id", "", "Stable idempotency key, reuse it only with identical bytes")
			child.Flags().StringVar(&mime, "mime-type", "", "Override the inferred MIME type")
		case "reply.files", "output.commit":
			child.Use += " <file-id> [file-id...]"
			child.Args = cobra.RangeArgs(1, 100)
		case "skill.read":
			child.Use += " <name>"
			child.Args = cobra.ExactArgs(1)
		default:
			child.Flags().StringVar(&raw, "json", "{}", "JSON object or - for stdin")
		}
		parent.AddCommand(child)
	}
	return root
}

// Keep the child-facing help self-contained. It runs without access to the
// management command catalog or any saved context.
var runExamples = map[string]string{
	"resources.list":   "lbctl run resources list -o json",
	"history.list":     `lbctl run history list --json '{"limit":10}'`,
	"knowledge.search": `lbctl run knowledge search --json '{"kb_id":"KB","query":"question","top_k":5}'`,
	"knowledge.read": `lbctl run knowledge read --json '{"kb_id":"KB","chunk_id":"CHUNK","window":1}'
lbctl run knowledge read --json '{"kb_id":"KB","document_id":"DOC","offset":0,"limit":5}'`,
	"knowledge.edit":      `lbctl run knowledge edit --json '{"kb_id":"KB","arguments":{"file_id":"FILE","expected_version":2,"old_text":"before","new_text":"after"}}'`,
	"interaction.request": `lbctl run interaction request --json '{"question":"Proceed?","options":[{"id":"yes","label":"Allow"},{"id":"no","label":"Deny"}]}'`,
	"tool.describe":       `lbctl run tool describe --json '{"name":"TOOL"}'`,
	"tool.call":           `lbctl run tool call --json '{"name":"TOOL","arguments":{}}'`,
	"workspace.describe":  `lbctl run workspace describe --json '{"operation_id":"OPERATION"}'`,
	"workspace.call":      `lbctl run workspace call --json '{"operation_id":"OPERATION","arguments":{}}'`,
	"result.read": `lbctl run result read --json '{"result_ref":"REF","offset":0,"limit":8192}'
lbctl run result read --json '{"result_ref":"REF","offset":8192}'`,
	"input.read":    "lbctl run input read att-1 --dest original.txt",
	"output.upload": "lbctl run output upload report.pdf --upload-id report-v1",
	"reply.files":   "lbctl run reply files FILE_ID",
	"output.commit": "lbctl run output commit FILE_ID",
}
