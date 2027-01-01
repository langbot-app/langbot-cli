package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/clientidentity"
	"github.com/langbot-app/langbot-cli/internal/config"
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/output"
	"github.com/langbot-app/langbot-cli/internal/progress"
	"github.com/langbot-app/langbot-cli/internal/requestbody"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/langbot-app/langbot-cli/internal/telemetry"
	"github.com/spf13/cobra"
)

type Dependencies struct {
	NoticeHome        string
	Telemetry         *telemetry.Client
	In                io.Reader
	Out               io.Writer
	Err               io.Writer
	LookupEnv         func(string) (string, bool)
	DefaultConfigPath func() (string, error)
	Transport         http.RoundTripper
	Version           string
	Commit            string
	BuildDate         string
	LocalRunner       deploy.Runner
	LocalHTTP         *http.Client
	LocalDir          string
	LocalLocatorPath  string
	LatestRelease     func(context.Context) (string, error)
}

type globalFlags struct {
	showConfigSecrets bool
	notice            string
	noticeMachine     bool
	display           *progress.Display
	language          string
	verbose           bool
	operationError    error
	memberSession     bool
	diagnosticDir     string

	asMember    bool
	listView    listViewOptions
	config      string
	configSet   bool
	context     string
	endpoint    string
	timeout     string
	apiKeyStdin bool
	output      string
	outputSet   bool
	commandPath string
	contextSet  bool
	endpointSet bool
	timeoutSet  bool
	exitCode    int
}

func Execute(ctx context.Context, args []string, deps Dependencies) int {
	deps = normalizeDependencies(deps)
	flags := &globalFlags{}
	service := app.New(app.Dependencies{
		In: deps.In, LookupEnv: deps.LookupEnv, DefaultConfigPath: func() (string, error) {
			if flags.config != "" {
				return flags.config, nil
			}
			return selectedConfigPath(deps, flags)
		},
		Transport: deps.Transport, Version: deps.Version, Commit: deps.Commit, BuildDate: deps.BuildDate,
		LocalRunner: deps.LocalRunner, LocalHTTP: deps.LocalHTTP, LocalDir: deps.LocalDir,
		LocalLocatorPath: deps.LocalLocatorPath, LatestRelease: deps.LatestRelease, LocalLogOut: deps.Out, LocalLogErr: deps.Err,
	})
	root := newRoot(deps, flags, service)
	root.AddCommand(newUpdateCommand(deps, flags))
	selected, remaining, _ := root.Find(args)
	if (selected == nil || commandPath(selected) != "schema") && RunEnvironment(deps.LookupEnv) {
		return ExecuteRun(ctx, args, deps)
	}
	var parseErr error
	var errorOutput string
	var privateOutput bool
	if selected != nil {
		parseErr = selected.ParseFlags(remaining)
		if parseErr != nil {
			errorOutput, privateOutput = outputOnFlagError(selected, remaining)
			flags.output = errorOutput
		} else {
			key, _ := selected.Flags().GetBool("key-stdout")
			link, _ := selected.Flags().GetBool("link-stdout")
			privateOutput = key || link
		}
	}
	_, formatErr := output.NormalizeFormat(flags.output)
	machine := (flags.output != "" && formatErr == nil) || (selected != nil && selected.Name() == "schema")
	helpRequested := humanHelpRequest(root, selected, parseErr)
	if helpRequested {
		machine = false
	}
	lang := i18n.English
	if selected == nil || selected.Name() != "schema" || deps.NoticeHome != "" || !machine {
		lang = i18n.Detect(flags.language, deps.LookupEnv, i18n.SystemLanguage)
	}
	verbose := flags.verbose
	restoreLanguage := i18n.UseMode(lang, machine)
	defer restoreLanguage()
	// Cobra shows help before it checks positional arguments on command groups.
	if parseErr == nil && selected != nil && !selected.Runnable() && selected.Flags().NArg() > 0 && !helpRequested {
		selectOutput(selected, flags)
		return emit(deps, flags, app.Result{}, unknownSubcommand(selected))
	}
	// Help requests (`--help`, `-h`, `help`) are what install scripts use to
	// probe capabilities with stderr discarded; they must not consume the
	// one-time terms notice, or the user never sees it.
	if deps.NoticeHome != "" && (selected == nil || commandPath(selected) != "upgrade.backups") && !hasHelpFlag(args) && (selected == nil || selected.Name() != "help") {
		var notice bytes.Buffer
		_ = i18n.FirstRun(deps.NoticeHome, &notice, lang)
		flags.notice, flags.noticeMachine = notice.String(), machine
	}
	root = newRoot(deps, flags, service)
	root.AddCommand(newUpdateCommand(deps, flags))
	if _, file := deps.Err.(*os.File); file && selected != nil && !hasHelpFlag(args) && selected.Name() != "help" && selected.Name() != "schema" {
		flags.display = progress.New(deps.Err, deps.LookupEnv, machine, verbose)
		ctx = progress.WithContext(ctx, flags.display)
	}
	root.SetArgs(args)
	var operation *telemetry.Operation
	if selected, _, _ := root.Find(args); selected != nil && !hasHelpFlag(args) {
		if name := lifecycleTelemetryCommand(root, selected); name != "" {
			ctx, operation = deps.Telemetry.Begin(ctx, name)
		}
	}
	executed, err := root.ExecuteContextC(ctx)
	showNotice(deps, flags)
	if flags.display != nil {
		flags.display.Finish(err == nil && flags.exitCode == 0)
	}
	if operation != nil {
		operationErr := err
		if operationErr == nil {
			operationErr = flags.operationError
		}
		if operationErr == nil && flags.exitCode != 0 {
			operationErr = errors.New(i18n.T("output failed"))
		}
		code := ""
		if operationErr != nil {
			code = result.AsError(operationErr).Type
		}
		var typed *result.Error
		if err != nil && !errors.As(err, &typed) {
			code = "input"
		}
		operation.Finish(operationErr, code)
	}
	passiveUpdateNotice(deps, flags)
	if err != nil {
		selectOutput(executed, flags)
		if parseErr != nil {
			flags.output, flags.outputSet = errorOutput, errorOutput != ""
		}
		var typed *result.Error
		if !errors.As(err, &typed) {
			err = commandInputError(executed)
		}
		if privateOutput {
			// Even errors before RunE must not be captured as credentials.
			deps.Out = deps.Err
		} else if executed != nil && flags.commandPath == "file.image.get" {
			// In raw output mode stdout belongs to the image, even on failure.
			if destination, _ := executed.Flags().GetString("out-file"); destination == "" {
				deps.Out = deps.Err
			}
		}
		return emit(deps, flags, app.Result{}, err)
	}
	return flags.exitCode
}

func normalizeDependencies(deps Dependencies) Dependencies {
	if deps.In == nil {
		deps.In = strings.NewReader("")
	}
	if deps.Out == nil {
		deps.Out = os.Stdout
	}
	if deps.Err == nil {
		deps.Err = os.Stderr
	}
	if deps.LookupEnv == nil {
		deps.LookupEnv = os.LookupEnv
	}
	if deps.DefaultConfigPath == nil {
		deps.DefaultConfigPath = config.DefaultPath
	}
	return deps
}

func newRoot(deps Dependencies, flags *globalFlags, service *app.Service) *cobra.Command {
	root := &cobra.Command{
		Use:           "lbctl",
		Short:         i18n.T("LangBot service management CLI"),
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return result.New("input", i18n.T("Unknown command or argument; run lbctl --help for available commands"))
			}
			if flags.outputSet {
				return emitCommand(deps, flags, app.Result{Data: map[string]any{"command": "lbctl"}}, nil)
			}
			_, err := fmt.Fprintln(deps.Out, i18n.Human("LangBot · Production-grade platform for building agentic IM bots · Open source")+"\n\n"+i18n.Human("Deploy:    lbctl install · upgrade · uninstall")+"\n"+i18n.Human("Manage:    lbctl status · start · stop · restart · logs")+"\n"+i18n.Human("Configure: lbctl context · model · bot · pipeline")+"\n\n"+i18n.Human("All commands: lbctl --help"))
			return err
		},
	}
	root.SetOut(deps.Out)
	root.SetErr(deps.Err)
	root.SetFlagErrorFunc(commandFlagError)
	persistent := root.PersistentFlags()
	persistent.StringVar(&flags.language, "lang", "", i18n.T("Output language: en or zh-Hans (auto-detected by default)"))
	persistent.BoolVar(&flags.verbose, "verbose", false, i18n.T("Show full subprocess output"))
	persistent.BoolVar(&flags.asMember, "as-member", false, i18n.T("Use a member session instead of an API Key"))
	persistent.StringVar(&flags.config, "config", "", i18n.T("Configuration file path; otherwise LANGBOT_CONFIG, then ~/.config/langbot/config.yaml"))
	persistent.StringVar(&flags.context, "context", "", i18n.T("Use the specified context"))
	persistent.StringVar(&flags.endpoint, "endpoint", "", i18n.T("Temporary service URL"))
	persistent.StringVar(&flags.timeout, "timeout", "", i18n.T("Operation timeout"))
	persistent.BoolVar(&flags.apiKeyStdin, "api-key-stdin", false, i18n.T("Read the request API Key from stdin; bounded by --timeout"))
	persistent.StringVarP(&flags.output, "output", "o", "", i18n.T("Output format: json or yaml; defaults to concise output (schema defaults to JSON)"))
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		commandPath := strings.ReplaceAll(strings.TrimPrefix(cmd.CommandPath(), "lbctl "), " ", ".")
		cmd.SetContext(clientidentity.WithContext(cmd.Context(), deps.Version, commandPath))
		identifier := commandPath
		if (commandPath == "op.call" || commandPath == "op.stream" || commandPath == "op.describe") && len(args) > 0 {
			identifier = args[0]
		}
		if flags.asMember || commandPath == "workspace.list" || memberOperation(identifier) {
			cmd.SetContext(config.AsMember(cmd.Context()))
		}
		selectOutput(cmd, flags)
		flags.configSet = cmd.InheritedFlags().Changed("config")
		if flags.configSet && strings.TrimSpace(flags.config) == "" {
			return result.New("input", i18n.T("config must not be empty"))
		}
		flags.contextSet = cmd.InheritedFlags().Changed("context")
		flags.endpointSet = cmd.InheritedFlags().Changed("endpoint")
		flags.timeoutSet = cmd.InheritedFlags().Changed("timeout")
		if !config.IsMember(cmd.Context()) && !offlineCommand(commandPath) && service.PrefersMember(connectionOptions(flags)) {
			cmd.SetContext(config.AsMember(cmd.Context()))
		}
		flags.memberSession = config.IsMember(cmd.Context())
		if flags.outputSet {
			if _, err := output.NormalizeFormat(flags.output); err != nil {
				return result.New("input", i18n.T("Invalid output format; use json or yaml"))
			}
		}
		return nil
	}
	root.AddCommand(newSetupCommand(deps, flags), newRuntimeCommand(service, deps, flags), newRunCommand(deps, flags))
	root.AddCommand(newContextCommand(service, deps, flags))
	root.AddCommand(newAuthCommand(service, deps, flags))
	addImageDownload(root, service, deps, flags)
	root.AddCommand(newStatusCommand(service, deps, flags))
	root.AddCommand(newInstanceListCommand(service, deps, flags))
	root.AddCommand(newDoctorCommand(service, deps, flags))
	root.AddCommand(newInstallCommand(service, deps, flags))
	root.AddCommand(newAutostartCommand(service, deps, flags))
	root.AddCommand(newSystemConfigCommand(service, deps, flags))
	root.AddCommand(newAdoptCommand(service, deps, flags))
	root.AddCommand(newLifecycleCommand(service, deps, flags, "start"))
	root.AddCommand(newLifecycleCommand(service, deps, flags, "stop"))
	root.AddCommand(newLifecycleCommand(service, deps, flags, "restart"))
	root.AddCommand(newUpgradeCommand(service, deps, flags))
	root.AddCommand(newMigrateCommand(service, deps, flags))
	root.AddCommand(newUninstallCommand(service, deps, flags))
	root.AddCommand(newLocalLogsCommand(service, deps, flags))
	root.AddCommand(newVersionCommand(service, deps, flags))
	root.AddCommand(newRawCommand(service, deps, flags))
	root.AddCommand(newAPICommand(service, deps, flags))
	root.AddCommand(newSchemaCommand(deps, flags))
	root.AddCommand(newIdentityCommand(service, deps, flags, "whoami"))
	root.AddCommand(newIdentityCommand(service, deps, flags, "capabilities"))
	root.AddCommand(newBotCommand(service, deps, flags))
	root.AddCommand(newPipelineCommand(service, deps, flags))
	root.AddCommand(newProviderCommand(service, deps, flags))
	root.AddCommand(newModelCommand(service, deps, flags))
	root.AddCommand(newTaskCommand(service, deps, flags))
	root.AddCommand(newKnowledgeBaseCommand(service, deps, flags))
	root.AddCommand(newKnowledgeEngineCommand(service, deps, flags), newKnowledgeParserCommand(service, deps, flags))
	root.AddCommand(newMonitoringCommand(service, deps, flags))
	addMonitoringTrace(root, service, deps, flags)
	addMonitoringWatch(root, service, deps, flags)
	root.AddCommand(newSandboxCommand(service, deps, flags))
	root.AddCommand(newPluginCommand(service, deps, flags))
	root.AddCommand(newSkillCommand(service, deps, flags))
	root.AddCommand(newMCPServerCommand(service, deps, flags))
	addOperationCommands(root, service, deps, flags)
	configureHumanHelp(root)
	configureExperience(root, deps, flags)
	return root
}

func newProviderCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "provider", Short: i18n.T("Manage Providers"), Args: cobra.NoArgs}
	command.AddCommand(&cobra.Command{Use: "list", Short: i18n.T("List Providers"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) { return service.ProviderList(cmd.Context(), connectionOptions(flags)) })
	}})
	command.AddCommand(&cobra.Command{Use: "get <uuid>", Short: i18n.T("Read a Provider"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ProviderGet(cmd.Context(), args[0], connectionOptions(flags))
		})
	}})
	var createFile string
	var createDryRun bool
	create := &cobra.Command{Use: "create", Short: i18n.T("Create a Provider"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		body, err := loadRequestBody(cmd.Context(), createFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ProviderCreate(cmd.Context(), body, createDryRun, connectionOptions(flags))
		})
	}}
	create.Flags().StringVar(&createFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	create.Flags().BoolVar(&createDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(create)
	var updateFile string
	var updateDryRun bool
	update := &cobra.Command{Use: "update <uuid>", Short: i18n.T("Update a Provider"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		body, err := loadRequestBody(cmd.Context(), updateFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ProviderUpdate(cmd.Context(), args[0], body, updateDryRun, connectionOptions(flags))
		})
	}}
	update.Flags().StringVar(&updateFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	update.Flags().BoolVar(&updateDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(update)
	var deleteYes, deleteDryRun bool
	deleteCommand := &cobra.Command{Use: "delete <uuid>", Short: i18n.T("Delete a Provider"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ProviderDelete(cmd.Context(), args[0], deleteYes, deleteDryRun, connectionOptions(flags))
		})
	}}
	deleteCommand.Flags().BoolVar(&deleteYes, "yes", false, i18n.T("Confirm deletion"))
	deleteCommand.Flags().BoolVar(&deleteDryRun, "dry-run", false, i18n.T("Check prerequisites without deleting"))
	command.AddCommand(deleteCommand)
	var scanType string
	var scanDryRun bool
	scan := &cobra.Command{Use: "scan-models <uuid>", Short: i18n.T("Scan Provider models"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ProviderScanModels(cmd.Context(), args[0], strings.ToLower(strings.TrimSpace(scanType)), scanDryRun, connectionOptions(flags))
		})
	}}
	scan.Flags().StringVar(&scanType, "type", "", i18n.T("Model type: llm, embedding or rerank"))
	scan.Flags().BoolVar(&scanDryRun, "dry-run", false, i18n.T("Check prerequisites without calling the service"))
	command.AddCommand(scan)
	return command
}

func newModelCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "model", Short: i18n.T("Manage Models"), Args: cobra.NoArgs}
	var listType, providerUUID string
	list := &cobra.Command{Use: "list", Short: i18n.T("List Models"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ModelList(cmd.Context(), strings.ToLower(strings.TrimSpace(listType)), providerUUID, connectionOptions(flags))
		})
	}}
	list.Flags().StringVar(&listType, "type", "", i18n.T("Model type: llm, embedding, rerank, asr or tts; defaults to aggregating the three original types"))
	list.Flags().StringVar(&providerUUID, "provider", "", i18n.T("Filter by Provider UUID"))
	command.AddCommand(list)
	var getType string
	get := &cobra.Command{Use: "get <uuid>", Short: i18n.T("Read a Model"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(getType) == "" {
			return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("model get requires --type")))
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ModelGet(cmd.Context(), strings.ToLower(strings.TrimSpace(getType)), args[0], connectionOptions(flags))
		})
	}}
	get.Flags().StringVar(&getType, "type", "", i18n.T("Model type: llm, embedding, rerank, asr or tts (required)"))
	command.AddCommand(get)
	command.AddCommand(&cobra.Command{
		Use: "chats <uuid>", Short: i18n.T("Find Chats using an LLM as their primary or fallback model"),
		Long:    i18n.T("Check the saved primary and fallback models of visible Chats, even after an LLM is deleted.\nUnknown rows could not be checked. Agents, workflows and temporary session overrides are excluded."),
		Example: "  lbctl model list --type llm\n  lbctl model chats <uuid>\n  lbctl model chats <uuid> -o json",
		Args:    cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return modelChats(cmd.Context(), service, connectionOptions(flags), args[0])
			})
		},
	})
	var createType, createFile string
	var createDryRun bool
	create := &cobra.Command{Use: "create", Short: i18n.T("Create a Model"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if strings.TrimSpace(createType) == "" {
			return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("model create requires --type")))
		}
		body, err := loadRequestBody(cmd.Context(), createFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ModelCreate(cmd.Context(), strings.ToLower(strings.TrimSpace(createType)), body, createDryRun, connectionOptions(flags))
		})
	}}
	create.Flags().StringVar(&createType, "type", "", i18n.T("Model type: llm, embedding, rerank, asr or tts (required)"))
	create.Flags().StringVar(&createFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	create.Flags().BoolVar(&createDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(create)
	var updateType, updateFile string
	var updateDryRun bool
	update := &cobra.Command{Use: "update <uuid>", Short: i18n.T("Update a Model"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(updateType) == "" {
			return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("model update requires --type")))
		}
		body, err := loadRequestBody(cmd.Context(), updateFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ModelUpdate(cmd.Context(), strings.ToLower(strings.TrimSpace(updateType)), args[0], body, updateDryRun, connectionOptions(flags))
		})
	}}
	update.Flags().StringVar(&updateType, "type", "", i18n.T("Model type: llm, embedding, rerank, asr or tts (required)"))
	update.Flags().StringVar(&updateFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	update.Flags().BoolVar(&updateDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(update)
	var deleteType string
	var deleteYes, deleteDryRun bool
	deleteCommand := &cobra.Command{Use: "delete <uuid>", Short: i18n.T("Delete a Model"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(deleteType) == "" {
			return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("model delete requires --type")))
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ModelDelete(cmd.Context(), strings.ToLower(strings.TrimSpace(deleteType)), args[0], deleteYes, deleteDryRun, connectionOptions(flags))
		})
	}}
	deleteCommand.Flags().StringVar(&deleteType, "type", "", i18n.T("Model type: llm, embedding, rerank, asr or tts (required)"))
	deleteCommand.Flags().BoolVar(&deleteYes, "yes", false, i18n.T("Confirm deletion"))
	deleteCommand.Flags().BoolVar(&deleteDryRun, "dry-run", false, i18n.T("Check prerequisites without deleting"))
	command.AddCommand(deleteCommand)
	var testType, testFile string
	var testDryRun bool
	test := &cobra.Command{Use: "test [uuid]", Short: i18n.T("Test a saved model or a draft with a provider call"), Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(testType) == "" {
			return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("model test requires --type")))
		}
		body, err := loadOptionalRequestBody(cmd.Context(), testFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		var uuid string
		if len(args) == 1 {
			uuid = args[0]
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ModelTest(cmd.Context(), strings.ToLower(strings.TrimSpace(testType)), uuid, body, testDryRun, connectionOptions(flags))
		})
	}}
	test.Flags().StringVar(&testType, "type", "", i18n.T("Model type: llm, embedding, rerank, asr or tts (required)"))
	test.Flags().StringVar(&testFile, "file", "", i18n.T("JSON/YAML model draft; omit the saved UUID. With a saved LLM, supply only extra_args. Use - for stdin."))
	test.Flags().BoolVar(&testDryRun, "dry-run", false, i18n.T("Check prerequisites without calling the service"))
	command.AddCommand(test)
	return command
}

func newBotCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "bot", Short: i18n.T("Manage Bot resources"), Args: cobra.NoArgs}
	command.AddCommand(&cobra.Command{
		Use: "list", Short: i18n.T("List Bots"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.BotList(cmd.Context(), connectionOptions(flags))
			})
		},
	})
	command.AddCommand(&cobra.Command{
		Use: "get <id>", Short: i18n.T("Read a Bot"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.BotGet(cmd.Context(), args[0], connectionOptions(flags))
			})
		},
	})
	command.AddCommand(newBotCreateCommand(service, deps, flags))
	command.AddCommand(newBotUpdateCommand(service, deps, flags))
	command.AddCommand(newBotDeleteCommand(service, deps, flags))
	return command
}

func newBotCreateCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var file string
	var dryRun bool
	command := &cobra.Command{
		Use: "create", Short: i18n.T("Create a Bot"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := loadRequestBody(cmd.Context(), file, flags.apiKeyStdin, deps.In)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.BotCreate(cmd.Context(), body, dryRun, connectionOptions(flags))
			})
		},
	}
	command.Flags().StringVar(&file, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	command.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check target and operation prerequisites without writing"))
	return command
}

func newBotUpdateCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var file string
	var dryRun bool
	command := &cobra.Command{
		Use: "update <id>", Short: i18n.T("Update a Bot"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := loadRequestBody(cmd.Context(), file, flags.apiKeyStdin, deps.In)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.BotUpdate(cmd.Context(), args[0], body, dryRun, connectionOptions(flags))
			})
		},
	}
	command.Flags().StringVar(&file, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	command.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check target and operation prerequisites without writing"))
	return command
}

func newBotDeleteCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var yes bool
	var dryRun bool
	command := &cobra.Command{
		Use: "delete <id>", Short: i18n.T("Delete a Bot"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.BotDelete(cmd.Context(), args[0], yes, dryRun, connectionOptions(flags))
			})
		},
	}
	command.Flags().BoolVar(&yes, "yes", false, i18n.T("Confirm deletion"))
	command.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check target and operation prerequisites without writing"))
	return command
}

func newPipelineCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "pipeline", Short: i18n.T("Manage Chat resources"), Args: cobra.NoArgs}
	command.AddCommand(&cobra.Command{
		Use: "list", Short: i18n.T("List Chats"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PipelineList(cmd.Context(), connectionOptions(flags))
			})
		},
	})
	command.AddCommand(&cobra.Command{
		Use: "get <id>", Short: i18n.T("Read a Chat"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PipelineGet(cmd.Context(), args[0], connectionOptions(flags))
			})
		},
	})
	command.AddCommand(newPipelineApplyCommand(service, deps, flags))
	command.AddCommand(newPipelineCopyCommand(service, deps, flags))
	command.AddCommand(newPipelineDeleteCommand(service, deps, flags))
	addPipelineExtensions(command, service, deps, flags)
	addPipelineRun(command, service, deps, flags)
	return command
}

func newPipelineApplyCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var file string
	var dryRun bool
	command := &cobra.Command{
		Use: "apply", Short: i18n.T("Create or update a Chat"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := loadRequestBody(cmd.Context(), file, flags.apiKeyStdin, deps.In)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PipelineApply(cmd.Context(), body, dryRun, connectionOptions(flags))
			})
		},
	}
	command.Flags().StringVar(&file, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	command.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check target and operation prerequisites without writing"))
	return command
}

func newPipelineCopyCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var dryRun bool
	command := &cobra.Command{
		Use: "copy <id>", Short: i18n.T("Copy a Chat"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PipelineCopy(cmd.Context(), args[0], dryRun, connectionOptions(flags))
			})
		},
	}
	command.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check target and operation prerequisites without writing"))
	return command
}

func newPipelineDeleteCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var yes bool
	var dryRun bool
	command := &cobra.Command{
		Use: "delete <id>", Short: i18n.T("Delete a Chat"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PipelineDelete(cmd.Context(), args[0], yes, dryRun, connectionOptions(flags))
			})
		},
	}
	command.Flags().BoolVar(&yes, "yes", false, i18n.T("Confirm deletion"))
	command.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check target and operation prerequisites without writing"))
	return command
}

func newTaskCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "task", Short: i18n.T("Show an asynchronous task"), Args: cobra.NoArgs}
	var taskType, taskKind string
	list := &cobra.Command{
		Use: "list", Short: i18n.T("List asynchronous tasks"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.TaskList(cmd.Context(), taskType, taskKind, connectionOptions(flags))
			})
		},
	}
	list.Flags().StringVar(&taskType, "type", "", i18n.T("Match task_type, e.g. user or system"))
	list.Flags().StringVar(&taskKind, "kind", "", i18n.T("Match kind exactly, e.g. plugin-operation or mcp-operation"))
	command.AddCommand(list)
	var wait bool
	var pollInterval time.Duration
	var waitTimeout time.Duration
	get := &cobra.Command{
		Use: "get <id>", Short: i18n.T("Read asynchronous task status"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if wait && (pollInterval <= 0 || waitTimeout <= 0) {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("Polling interval and wait timeout must be positive")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				options := connectionOptions(flags)
				if !wait {
					return service.TaskGet(cmd.Context(), args[0], options)
				}
				return service.TaskWait(cmd.Context(), args[0], app.WaitOptions{
					Wait: true, PollInterval: pollInterval, WaitTimeout: waitTimeout,
				}, options)
			})
		},
	}
	get.Flags().BoolVar(&wait, "wait", false, i18n.T("Wait for the task to reach a terminal state"))
	get.Flags().DurationVar(&pollInterval, "poll-interval", time.Second, i18n.T("Task polling interval"))
	get.Flags().DurationVar(&waitTimeout, "wait-timeout", 5*time.Minute, i18n.T("Local wait timeout"))
	command.AddCommand(get)
	return command
}

func newKnowledgeBaseCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "knowledge-base", Aliases: []string{"kb"}, Short: i18n.T("Manage knowledge bases"), Args: cobra.NoArgs}
	command.AddCommand(newKnowledgeEvaluateCommand(service, deps, flags), newKnowledgeDocumentCommand(service, deps, flags))
	command.AddCommand(&cobra.Command{Use: "list", Short: i18n.T("List knowledge bases"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) { return service.KnowledgeBaseList(cmd.Context(), connectionOptions(flags)) })
	}})
	command.AddCommand(&cobra.Command{Use: "get <id>", Short: i18n.T("Read a knowledge base"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.KnowledgeBaseGet(cmd.Context(), args[0], connectionOptions(flags))
		})
	}})
	var createFile string
	var createDryRun bool
	create := &cobra.Command{Use: "create", Short: i18n.T("Create a knowledge base"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		body, err := loadRequestBody(cmd.Context(), createFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.KnowledgeBaseCreate(cmd.Context(), body, createDryRun, connectionOptions(flags))
		})
	}}
	create.Flags().StringVar(&createFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	create.Flags().BoolVar(&createDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(create)
	var updateFile string
	var updateDryRun bool
	update := &cobra.Command{Use: "update <id>", Short: i18n.T("Update a knowledge base"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		body, err := loadRequestBody(cmd.Context(), updateFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.KnowledgeBaseUpdate(cmd.Context(), args[0], body, updateDryRun, connectionOptions(flags))
		})
	}}
	update.Flags().StringVar(&updateFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	update.Flags().BoolVar(&updateDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(update)
	var deleteYes, deleteDryRun bool
	deleteCommand := &cobra.Command{Use: "delete <id>", Short: i18n.T("Delete a knowledge base"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.KnowledgeBaseDelete(cmd.Context(), args[0], deleteYes, deleteDryRun, connectionOptions(flags))
		})
	}}
	deleteCommand.Flags().BoolVar(&deleteYes, "yes", false, i18n.T("Confirm deletion"))
	deleteCommand.Flags().BoolVar(&deleteDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(deleteCommand)
	var retrieveFile string
	retrieve := &cobra.Command{Use: "retrieve <id>", Short: i18n.T("Search a knowledge base"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		body, err := loadRequestBody(cmd.Context(), retrieveFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.KnowledgeBaseRetrieve(cmd.Context(), args[0], body, connectionOptions(flags))
		})
	}}
	retrieve.Flags().StringVar(&retrieveFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	command.AddCommand(retrieve)
	files := &cobra.Command{Use: "file", Short: i18n.T("Manage knowledge-base files"), Args: cobra.NoArgs}
	files.AddCommand(&cobra.Command{Use: "list <id>", Short: i18n.T("List knowledge-base files"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.KnowledgeBaseFileList(cmd.Context(), args[0], connectionOptions(flags))
		})
	}})
	files.AddCommand(&cobra.Command{Use: "get <kb-id> <document-id>", Short: i18n.T("Get one knowledge-base document by its UUID"), Example: "  lbctl knowledge-base file get <kb-id> <document-id>\n  lbctl --as-member knowledge-base file get <kb-id> <document-id> -o json", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.KnowledgeBaseFileGet(cmd.Context(), args[0], args[1], connectionOptions(flags))
		})
	}})
	var fileYes, fileDryRun bool
	fileDelete := &cobra.Command{Use: "delete <id> <file-id>", Short: i18n.T("Delete a knowledge-base file"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.KnowledgeBaseFileDelete(cmd.Context(), args[0], args[1], fileYes, fileDryRun, connectionOptions(flags))
		})
	}}
	fileDelete.Flags().BoolVar(&fileYes, "yes", false, i18n.T("Confirm deletion"))
	fileDelete.Flags().BoolVar(&fileDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	files.AddCommand(fileDelete)
	command.AddCommand(files)
	var filenames []string
	var directory string
	var artifactID string
	var parserPluginID string
	var journalPath string
	var resume bool
	var dryRun bool
	var wait bool
	var pollInterval time.Duration
	var waitTimeout time.Duration
	ingest := &cobra.Command{
		Use: "ingest <knowledge-base-id>", Short: i18n.T("Ingest local documents or an existing Artifact into a knowledge base"), Args: cobra.ExactArgs(1),
		Example: "  lbctl knowledge-base ingest <id> --file guide.pdf --file faq.md --wait\n  lbctl knowledge-base ingest <id> --dir ./documents --dry-run\n  lbctl knowledge-base ingest <id> --artifact <artifact-id> --wait",
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRun && wait {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("--dry-run cannot be combined with --wait")))
			}
			if wait && (pollInterval <= 0 || waitTimeout <= 0) {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("Polling interval and wait timeout must be positive")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				waitOptions := app.WaitOptions{Wait: wait, PollInterval: pollInterval, WaitTimeout: waitTimeout}
				options := connectionOptions(flags)
				if cmd.Flags().Changed("artifact") {
					for _, local := range ingestLocalFlags {
						if cmd.Flags().Changed(local) {
							return app.Result{}, result.New("input", i18n.T(ingestArtifactConflict))
						}
					}
					return service.KnowledgeBaseIngestArtifact(cmd.Context(), args[0], artifactID, parserPluginID, dryRun, waitOptions, options)
				}
				if journalPath != "" || resume {
					return service.KnowledgeBaseIngestJournal(cmd.Context(), args[0], filenames, directory, parserPluginID, journalPath, resume, dryRun, waitOptions, options)
				}
				return service.KnowledgeBaseIngestFiles(cmd.Context(), args[0], filenames, directory, parserPluginID, dryRun, waitOptions, options)
			})
		},
	}
	ingest.Flags().StringArrayVar(&filenames, "file", nil, i18n.T("Local document path (repeatable)"))
	ingest.Flags().StringVar(&artifactID, "artifact", "", i18n.T("Ingest an owned Artifact by ID without re-uploading it"))
	ingest.Flags().StringVar(&directory, "dir", "", i18n.T("Recursively import a directory, skipping dotfiles and symbolic links; can combine with --file"))
	ingest.Flags().StringVar(&parserPluginID, "parser-plugin-id", "", i18n.T("Optional parser plugin ID"))
	ingest.Flags().StringVar(&journalPath, "journal", "", i18n.T("Durable local ingestion progress journal"))
	ingest.Flags().BoolVar(&resume, "resume", false, i18n.T("Resume the same input group with --journal"))
	ingest.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check prerequisites without uploading or submitting"))
	ingest.Flags().BoolVar(&wait, "wait", false, i18n.T("Wait for each document to finish indexing. For ZIP archives, extract first and use --dir"))
	ingest.Flags().DurationVar(&pollInterval, "poll-interval", time.Second, i18n.T("Task polling interval"))
	ingest.Flags().DurationVar(&waitTimeout, "wait-timeout", 5*time.Minute, i18n.T("Local wait timeout for each file"))
	command.AddCommand(ingest)
	return command
}

var ingestLocalFlags = [...]string{"file", "dir", "journal", "resume"}

const ingestArtifactConflict = "--artifact cannot be combined with --file, --dir, --journal or --resume"

func newPluginCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "plugin", Short: i18n.T("Manage Plugins"), Args: cobra.NoArgs}
	command.AddCommand(&cobra.Command{Use: "list", Short: i18n.T("List Plugins"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) { return service.PluginList(cmd.Context(), connectionOptions(flags)) })
	}})
	command.AddCommand(&cobra.Command{Use: "get <author> <name>", Short: i18n.T("Read a Plugin"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.PluginGet(cmd.Context(), args[0], args[1], connectionOptions(flags))
		})
	}})
	configCommand := &cobra.Command{Use: "config", Short: i18n.T("Manage Plugin configuration"), Args: cobra.NoArgs}
	configCommand.AddCommand(&cobra.Command{Use: "get <author> <name>", Short: i18n.T("Read Plugin configuration"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.PluginConfigGet(cmd.Context(), args[0], args[1], connectionOptions(flags))
		})
	}})
	var configFile string
	var configDryRun bool
	configUpdate := &cobra.Command{Use: "update <author> <name>", Short: i18n.T("Update Plugin configuration"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		body, err := loadRequestBody(cmd.Context(), configFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.PluginConfigUpdate(cmd.Context(), args[0], args[1], body, configDryRun, connectionOptions(flags))
		})
	}}
	configUpdate.Flags().StringVar(&configFile, "file", "", i18n.T("JSON/YAML configuration file; use - to read stdin"))
	configUpdate.Flags().BoolVar(&configDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	configCommand.AddCommand(configUpdate)
	command.AddCommand(configCommand)
	var logLevel string
	var logLimit int
	logs := &cobra.Command{Use: "logs <author> <name>", Short: i18n.T("Read Plugin logs"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.PluginLogs(cmd.Context(), args[0], args[1], logLevel, logLimit, connectionOptions(flags))
		})
	}}
	logs.Flags().StringVar(&logLevel, "level", "", i18n.T("Filter by log level"))
	logs.Flags().IntVar(&logLimit, "limit", 200, i18n.T("Number of log entries to return, maximum 500"))
	command.AddCommand(logs)
	var deleteData, deleteConfirmed, deleteDryRun, deleteWait bool
	var deletePollInterval, deleteWaitTimeout time.Duration
	deleteCommand := &cobra.Command{Use: "delete <author> <name>", Short: i18n.T("Delete a Plugin"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		if err := validateWaitFlags(deleteDryRun, deleteWait, deletePollInterval, deleteWaitTimeout); err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.PluginDelete(cmd.Context(), args[0], args[1], deleteData, deleteConfirmed, deleteDryRun, deleteWait, app.WaitOptions{Wait: deleteWait, PollInterval: deletePollInterval, WaitTimeout: deleteWaitTimeout}, connectionOptions(flags))
		})
	}}
	deleteCommand.Flags().BoolVar(&deleteData, "delete-data", false, i18n.T("Also delete Plugin data"))
	deleteCommand.Flags().BoolVar(&deleteConfirmed, "yes", false, i18n.T("Confirm deletion"))
	deleteCommand.Flags().BoolVar(&deleteDryRun, "dry-run", false, i18n.T("Check prerequisites without deleting"))
	deleteCommand.Flags().BoolVar(&deleteWait, "wait", false, i18n.T("Wait for deletion to finish and verify by reading back"))
	deleteCommand.Flags().DurationVar(&deletePollInterval, "poll-interval", time.Second, i18n.T("Task polling interval"))
	deleteCommand.Flags().DurationVar(&deleteWaitTimeout, "wait-timeout", 5*time.Minute, i18n.T("Local wait timeout"))
	command.AddCommand(deleteCommand)
	install := &cobra.Command{Use: "install", Short: i18n.T("Install a Plugin"), Args: cobra.NoArgs}
	newTaskFlags := func(cmd *cobra.Command, dryRun, wait *bool, pollInterval, waitTimeout *time.Duration) {
		cmd.Flags().BoolVar(dryRun, "dry-run", false, i18n.T("Check prerequisites without installing or upgrading"))
		cmd.Flags().BoolVar(wait, "wait", false, i18n.T("Wait for the task to reach a terminal state"))
		cmd.Flags().DurationVar(pollInterval, "poll-interval", time.Second, i18n.T("Task polling interval"))
		cmd.Flags().DurationVar(waitTimeout, "wait-timeout", 5*time.Minute, i18n.T("Local wait timeout"))
	}
	var githubFile, githubBranch, githubSubdir string
	var githubDryRun, githubWait, githubConfirm bool
	var githubPollInterval, githubWaitTimeout time.Duration
	github := &cobra.Command{Use: "github [OWNER/REPO]", Short: i18n.T("Install a Plugin from GitHub"), Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateWaitFlags(githubDryRun, githubWait, githubPollInterval, githubWaitTimeout); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			var body map[string]any
			var err error
			if len(args) == 0 && githubFile != "" && !cmd.Flags().Changed("branch") && !cmd.Flags().Changed("subdir") {
				body, err = loadRequestBody(cmd.Context(), githubFile, flags.apiKeyStdin, deps.In)
			} else if len(args) == 1 && !cmd.Flags().Changed("file") && strings.TrimSpace(githubBranch) != "" {
				body, err = githubBranchBody(args[0], githubBranch, githubSubdir)
			} else {
				err = result.New("input", i18n.T("Provide OWNER/REPO with --branch (optionally --subdir), or use --file alone"))
			}
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PluginInstallGitHub(cmd.Context(), body, githubDryRun, githubWait, app.WaitOptions{ConfirmPermissions: githubConfirm, Wait: githubWait, PollInterval: githubPollInterval, WaitTimeout: githubWaitTimeout}, connectionOptions(flags))
			})
		},
	}
	github.Example = "  lbctl plugin install github acme/plugins --branch staging --subdir plugins/search --wait\n  lbctl plugin install github --file plugin.yaml --wait"
	github.Flags().StringVar(&githubFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	github.Flags().StringVar(&githubBranch, "branch", "", i18n.T("Install the named branch of OWNER/REPO"))
	github.Flags().StringVar(&githubSubdir, "subdir", "", i18n.T("Plugin directory within the branch (defaults to the repository root)"))
	github.Flags().BoolVar(&githubConfirm, "confirm-permissions", false, i18n.T("Wait for installation, confirm all declared permissions and enable"))
	newTaskFlags(github, &githubDryRun, &githubWait, &githubPollInterval, &githubWaitTimeout)
	install.AddCommand(github)

	var marketplaceFile, marketplaceVersion string
	var marketplaceDryRun, marketplaceWait, marketplaceConfirm bool
	var marketplacePollInterval, marketplaceWaitTimeout time.Duration
	marketplace := &cobra.Command{Use: "marketplace [author name]", Short: i18n.T("Install a Plugin from Marketplace"), Args: func(_ *cobra.Command, args []string) error {
		if len(args) != 0 && len(args) != 2 {
			return result.New("input", i18n.T("Provide author name or use --file"))
		}
		return nil
	},
		RunE: func(cmd *cobra.Command, args []string) error {
			body := map[string]any{}
			if len(args) == 2 {
				if marketplaceFile != "" {
					return result.New("input", i18n.T("author name cannot be combined with --file"))
				}
				body["plugin_author"], body["plugin_name"] = args[0], args[1]
			} else {
				var err error
				body, err = loadRequestBody(cmd.Context(), marketplaceFile, flags.apiKeyStdin, deps.In)
				if err != nil {
					return emitCommand(deps, flags, app.Result{}, err)
				}
			}
			if marketplaceVersion != "" {
				body["plugin_version"] = marketplaceVersion
			}
			if err := validateWaitFlags(marketplaceDryRun, marketplaceWait, marketplacePollInterval, marketplaceWaitTimeout); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PluginInstallMarketplace(cmd.Context(), body, marketplaceDryRun, marketplaceWait, app.WaitOptions{ConfirmPermissions: marketplaceConfirm, UseOperations: len(args) == 2, Wait: marketplaceWait, PollInterval: marketplacePollInterval, WaitTimeout: marketplaceWaitTimeout}, connectionOptions(flags))
			})
		},
	}
	marketplace.Flags().StringVar(&marketplaceFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	marketplace.Flags().StringVar(&marketplaceVersion, "version", "", i18n.T("Specify Marketplace version"))
	marketplace.Flags().BoolVar(&marketplaceConfirm, "confirm-permissions", false, i18n.T("Wait for installation, confirm all declared permissions and enable"))
	newTaskFlags(marketplace, &marketplaceDryRun, &marketplaceWait, &marketplacePollInterval, &marketplaceWaitTimeout)
	install.AddCommand(marketplace)

	var localFile string
	var localDryRun, localWait, localConfirm bool
	var localPollInterval, localWaitTimeout time.Duration
	local := &cobra.Command{Use: "local", Short: i18n.T("Install a Plugin from a local package"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateWaitFlags(localDryRun, localWait, localPollInterval, localWaitTimeout); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PluginInstallLocal(cmd.Context(), localFile, localDryRun, localWait, app.WaitOptions{ConfirmPermissions: localConfirm, Wait: localWait, PollInterval: localPollInterval, WaitTimeout: localWaitTimeout}, connectionOptions(flags))
			})
		},
	}
	local.Flags().StringVar(&localFile, "file", "", i18n.T("Local Plugin package file"))
	local.Flags().BoolVar(&localConfirm, "confirm-permissions", false, i18n.T("Wait for installation, confirm all declared permissions and enable"))
	newTaskFlags(local, &localDryRun, &localWait, &localPollInterval, &localWaitTimeout)
	install.AddCommand(local)
	command.AddCommand(install)

	var upgradeDryRun, upgradeWait, upgradeConfirm bool
	var upgradePollInterval, upgradeWaitTimeout time.Duration
	upgrade := &cobra.Command{Use: "upgrade <author> <name>", Short: i18n.T("Upgrade an installed Plugin"), Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateWaitFlags(upgradeDryRun, upgradeWait || (upgradeConfirm && !upgradeDryRun), upgradePollInterval, upgradeWaitTimeout); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PluginUpgrade(cmd.Context(), args[0], args[1], upgradeDryRun, upgradeWait, app.WaitOptions{Wait: upgradeWait, ConfirmPermissions: upgradeConfirm, PollInterval: upgradePollInterval, WaitTimeout: upgradeWaitTimeout}, connectionOptions(flags))
			})
		},
	}
	newTaskFlags(upgrade, &upgradeDryRun, &upgradeWait, &upgradePollInterval, &upgradeWaitTimeout)
	upgrade.Flags().BoolVar(&upgradeConfirm, "confirm-permissions", false, i18n.T("Wait for upgrade and confirm all declared plugin permissions"))
	command.AddCommand(upgrade)
	var restoreDryRun, restoreYes bool
	var restoreWait app.WaitOptions
	restore := &cobra.Command{
		Use: "restore <author> <name>", Short: i18n.T("Restore a Plugin unloaded for inactivity"),
		Long:    i18n.T("Restore the saved installation and keep its configuration, permissions and enable setting. Use --wait to verify the result. No new permissions are granted."),
		Example: "  lbctl plugin restore example demo --dry-run\n  lbctl plugin restore example demo --yes --wait",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateWaitFlags(restoreDryRun, restoreWait.Wait, restoreWait.PollInterval, restoreWait.WaitTimeout); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.PluginRestore(cmd.Context(), args[0], args[1], restoreYes, restoreDryRun, restoreWait, connectionOptions(flags))
			})
		},
	}
	newTaskFlags(restore, &restoreDryRun, &restoreWait.Wait, &restoreWait.PollInterval, &restoreWait.WaitTimeout)
	restore.Flags().Lookup("dry-run").Usage = i18n.T("Check prerequisites without writing")
	restore.Flags().BoolVar(&restoreYes, "yes", false, i18n.T("Confirm restoring the saved Plugin installation"))
	command.AddCommand(restore)
	return command
}

func newSkillCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "skill", Short: i18n.T("Manage Skills"), Args: cobra.NoArgs}
	command.AddCommand(newSkillPushCommand(service, deps, flags))
	command.AddCommand(newSkillRevisionsCommand(service, deps, flags))
	command.AddCommand(newSkillRestoreCommand(service, deps, flags))
	command.AddCommand(&cobra.Command{Use: "list", Short: i18n.T("List Skills"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) { return service.SkillList(cmd.Context(), connectionOptions(flags)) })
	}})
	command.AddCommand(&cobra.Command{Use: "get <name>", Short: i18n.T("Read a Skill"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) { return service.SkillGet(cmd.Context(), args[0], connectionOptions(flags)) })
	}})
	var createFile string
	var createDryRun bool
	create := &cobra.Command{Use: "create", Short: i18n.T("Create a Skill"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		body, err := loadRequestBody(cmd.Context(), createFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.SkillCreate(cmd.Context(), body, createDryRun, connectionOptions(flags))
		})
	}}
	create.Flags().StringVar(&createFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	create.Flags().BoolVar(&createDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(create)
	var updateFile string
	var updateDryRun bool
	update := &cobra.Command{Use: "update <name>", Short: i18n.T("Update a Skill"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		body, err := loadRequestBody(cmd.Context(), updateFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.SkillUpdate(cmd.Context(), args[0], body, updateDryRun, connectionOptions(flags))
		})
	}}
	update.Example = i18n.T("  lbctl skill get demo -o json\n  # edit.yaml = {\"instructions\":\"Updated instructions\",\"base_revision\":\"<revision>\"}\n  lbctl skill update demo --file edit.yaml --dry-run\n  lbctl skill update demo --file edit.yaml")
	update.Flags().StringVar(&updateFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	update.Flags().BoolVar(&updateDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(update)
	var deleteConfirmed, deleteDryRun bool
	deleteCommand := &cobra.Command{Use: "delete <name>", Short: i18n.T("Delete a Skill"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.SkillDelete(cmd.Context(), args[0], deleteConfirmed, deleteDryRun, connectionOptions(flags))
		})
	}}
	deleteCommand.Flags().BoolVar(&deleteConfirmed, "yes", false, i18n.T("Confirm deletion"))
	deleteCommand.Flags().BoolVar(&deleteDryRun, "dry-run", false, i18n.T("Check prerequisites without deleting"))
	command.AddCommand(deleteCommand)
	var filesPath string
	var includeHidden bool
	fileCommand := &cobra.Command{Use: "file", Short: i18n.T("Manage Skill files"), Args: cobra.NoArgs}
	files := &cobra.Command{Use: "list <name>", Short: i18n.T("List Skill files"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.SkillFiles(cmd.Context(), args[0], filesPath, includeHidden, connectionOptions(flags))
		})
	}}
	files.Flags().StringVar(&filesPath, "path", ".", i18n.T("Relative directory in the Skill package"))
	files.Flags().BoolVar(&includeHidden, "include-hidden", false, i18n.T("Include hidden files"))
	fileCommand.AddCommand(files)
	fileCommand.AddCommand(&cobra.Command{Use: "read <name> <path>", Short: i18n.T("Read a Skill file"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.SkillFileRead(cmd.Context(), args[0], args[1], connectionOptions(flags))
		})
	}})
	var contentFile, baseRevision string
	var fileDryRun bool
	fileWrite := &cobra.Command{Use: "write <name> <path>", Short: i18n.T("Write a Skill file"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("base-revision") && strings.TrimSpace(baseRevision) == "" {
			return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("Skill base_revision must be a non-empty string")))
		}
		if err := requestbody.ValidateSources(contentFile, flags.apiKeyStdin); err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		content, err := requestbody.LoadText(cmd.Context(), contentFile, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.SkillFileWrite(cmd.Context(), args[0], args[1], content, fileDryRun, connectionOptions(flags), baseRevision)
		})
	}}
	fileWrite.Example = "  lbctl skill file read demo SKILL.md -o json\n  lbctl skill file write demo SKILL.md --file content.md --base-revision <revision>"
	fileWrite.Flags().StringVar(&contentFile, "file", "", i18n.T("UTF-8 text file or - for stdin. Use skill push --dir for binary resources"))
	fileWrite.Flags().StringVar(&baseRevision, "base-revision", "", i18n.T("Base revision from skill get or skill file read; omitted uses the current revision"))
	fileWrite.Flags().BoolVar(&fileDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	fileCommand.AddCommand(fileWrite)
	command.AddCommand(fileCommand)
	command.AddCommand(&cobra.Command{Use: "preview <name>", Short: i18n.T("Preview a Skill"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.SkillPreview(cmd.Context(), args[0], connectionOptions(flags))
		})
	}})
	install := &cobra.Command{Use: "install", Short: i18n.T("Install a Skill"), Args: cobra.NoArgs}
	var githubFile string
	var githubDryRun bool
	github := &cobra.Command{Use: "github", Short: i18n.T("Install a Skill from GitHub"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := loadRequestBody(cmd.Context(), githubFile, flags.apiKeyStdin, deps.In)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.SkillInstallGitHub(cmd.Context(), body, githubDryRun, connectionOptions(flags))
			})
		},
	}
	github.Flags().StringVar(&githubFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	github.Flags().BoolVar(&githubDryRun, "dry-run", false, i18n.T("Use server preview without installing"))
	install.AddCommand(github)

	var sourcePaths []string
	var uploadFile, uploadDirectory string
	var uploadDryRun bool
	upload := &cobra.Command{Use: "upload", Short: i18n.T("Install a Skill from ZIP or a local directory"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if (uploadFile == "") == (uploadDirectory == "") {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("Provide exactly one --file or --dir")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				if uploadDirectory != "" {
					return service.SkillInstallDirectory(cmd.Context(), uploadDirectory, sourcePaths, uploadDryRun, connectionOptions(flags))
				}
				return service.SkillInstallUpload(cmd.Context(), uploadFile, sourcePaths, uploadDryRun, connectionOptions(flags))
			})
		},
	}
	upload.Example = "  lbctl skill install upload --dir ./my-skill --dry-run\n  lbctl skill install upload --dir ./my-skill\n  lbctl skill install upload --file skill.zip"
	upload.Flags().StringVar(&uploadFile, "file", "", i18n.T("Skill ZIP file"))
	upload.Flags().StringVar(&uploadDirectory, "dir", "", i18n.T("Local Skill directory; packaged as ZIP before upload"))
	upload.Flags().StringSliceVar(&sourcePaths, "source-path", nil, i18n.T("Skill package source_paths; repeatable"))
	upload.Flags().BoolVar(&uploadDryRun, "dry-run", false, i18n.T("Use server preview without installing"))
	install.AddCommand(upload)
	command.AddCommand(install)
	return command
}

func newMCPServerCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "mcp-server", Short: i18n.T("Manage MCP Servers"), Args: cobra.NoArgs}
	command.AddCommand(&cobra.Command{Use: "list", Short: i18n.T("List MCP Servers"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return emitCall(deps, flags, func() (app.Result, error) { return service.MCPServerList(cmd.Context(), connectionOptions(flags)) })
	}})
	command.AddCommand(&cobra.Command{Use: "get <server-name>", Short: i18n.T("Read an MCP Server"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.MCPServerGet(cmd.Context(), args[0], connectionOptions(flags))
		})
	}})
	var createFile string
	var createDryRun bool
	create := &cobra.Command{Use: "create", Short: i18n.T("Create an MCP Server"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		body, err := loadRequestBody(cmd.Context(), createFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.MCPServerCreate(cmd.Context(), body, createDryRun, connectionOptions(flags))
		})
	}}
	create.Flags().StringVar(&createFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	create.Flags().BoolVar(&createDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(create)
	var updateFile string
	var updateDryRun bool
	update := &cobra.Command{Use: "update <server-name>", Short: i18n.T("Update an MCP Server"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		body, err := loadRequestBody(cmd.Context(), updateFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.MCPServerUpdate(cmd.Context(), args[0], body, updateDryRun, connectionOptions(flags))
		})
	}}
	update.Flags().StringVar(&updateFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	update.Flags().BoolVar(&updateDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(update)
	var deleteYes, deleteDryRun bool
	deleteCommand := &cobra.Command{Use: "delete <server-name>", Short: i18n.T("Delete an MCP Server"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.MCPServerDelete(cmd.Context(), args[0], deleteYes, deleteDryRun, connectionOptions(flags))
		})
	}}
	deleteCommand.Flags().BoolVar(&deleteYes, "yes", false, i18n.T("Confirm deletion"))
	deleteCommand.Flags().BoolVar(&deleteDryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
	command.AddCommand(deleteCommand)
	command.AddCommand(&cobra.Command{Use: "resources <server-name>", Short: i18n.T("List MCP resources"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.MCPServerResources(cmd.Context(), args[0], connectionOptions(flags))
		})
	}})
	command.AddCommand(&cobra.Command{Use: "resource-templates <server-name>", Short: i18n.T("List MCP resource templates"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.MCPServerResourceTemplates(cmd.Context(), args[0], connectionOptions(flags))
		})
	}})
	var readFile string
	read := &cobra.Command{Use: "resource-read <server-name>", Short: i18n.T("Read an MCP resource"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		body, err := loadRequestBody(cmd.Context(), readFile, flags.apiKeyStdin, deps.In)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.MCPServerResourceRead(cmd.Context(), args[0], body, connectionOptions(flags))
		})
	}}
	read.Flags().StringVar(&readFile, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	command.AddCommand(read)
	var level string
	var limit int
	logs := &cobra.Command{Use: "logs <server-name>", Short: i18n.T("Read MCP logs"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.MCPServerLogs(cmd.Context(), args[0], level, limit, connectionOptions(flags))
		})
	}}
	logs.Flags().StringVar(&level, "level", "", i18n.T("Filter by log level"))
	logs.Flags().IntVar(&limit, "limit", 200, i18n.T("Number of log entries to return, maximum 500"))
	command.AddCommand(logs)
	var file string
	var dryRun, wait bool
	var pollInterval, waitTimeout time.Duration
	testCommand := &cobra.Command{Use: "test [server-name]", Short: i18n.T("Test MCP Server connection"), Args: cobra.MaximumNArgs(1),
		Long:    i18n.T("Test a saved MCP server by name, or use --file to test an enabled temporary copy of a draft configuration. The draft is never saved. The legacy _ --file form also tests a draft."),
		Example: "  lbctl mcp-server test production --wait\n  lbctl mcp-server test --file server.yaml --wait",
		RunE: func(cmd *cobra.Command, args []string) error {
			name := "_"
			if len(args) != 0 {
				name = args[0]
			} else if file == "" {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("Specify a saved MCP server name or use --file to test a draft.")))
			}
			body, err := loadOptionalRequestBody(cmd.Context(), file, flags.apiKeyStdin, deps.In)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			if err := validateWaitFlags(dryRun, wait, pollInterval, waitTimeout); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.MCPServerTest(cmd.Context(), name, body, dryRun, wait, app.WaitOptions{Wait: wait, PollInterval: pollInterval, WaitTimeout: waitTimeout}, connectionOptions(flags))
			})
		},
	}
	testCommand.Flags().StringVar(&file, "file", "", i18n.T("Draft MCP server configuration in JSON/YAML (- reads stdin)"))
	testCommand.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check prerequisites without running the test"))
	testCommand.Flags().BoolVar(&wait, "wait", false, i18n.T("Wait for the task to reach a terminal state"))
	testCommand.Flags().DurationVar(&pollInterval, "poll-interval", time.Second, i18n.T("Task polling interval"))
	testCommand.Flags().DurationVar(&waitTimeout, "wait-timeout", 5*time.Minute, i18n.T("Local wait timeout"))
	command.AddCommand(testCommand)
	return command
}

func validateWaitFlags(dryRun, wait bool, pollInterval, waitTimeout time.Duration) error {
	if dryRun && wait {
		return result.New("input", i18n.T("--dry-run cannot be combined with --wait"))
	}
	if wait && (pollInterval <= 0 || waitTimeout <= 0) {
		return result.New("input", i18n.T("Polling interval and wait timeout must be positive"))
	}
	return nil
}

var githubRepositorySlug = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

func githubBranchBody(repository, branch, subdir string) (map[string]any, error) {
	owner, repo, _ := strings.Cut(repository, "/")
	if !githubRepositorySlug.MatchString(repository) || repo == "." || repo == ".." {
		return nil, result.New("input", i18n.T("Use a GitHub repository in OWNER/REPO form"))
	}
	body := map[string]any{"source_type": "branch", "owner": owner, "repo": repo, "ref": branch}
	if subdir != "" {
		if !fs.ValidPath(subdir) || subdir == "." || strings.ContainsAny(subdir, "\\:\x00") {
			return nil, result.New("input", i18n.T("--subdir must be a relative path inside the repository; omit it for the root"))
		}
		body["source_subdir"] = subdir
	}
	return body, nil
}

func loadRequestBody(ctx context.Context, file string, apiKeyStdin bool, stdin io.Reader) (map[string]any, error) {
	if strings.TrimSpace(file) == "" {
		return nil, result.New("input", i18n.T("Missing required option --file; use --file <file> or --file -, see --help for usage"))
	}
	if err := requestbody.ValidateSources(file, apiKeyStdin); err != nil {
		return nil, err
	}
	return requestbody.Load(ctx, file, stdin)
}

func loadOptionalRequestBody(ctx context.Context, file string, apiKeyStdin bool, stdin io.Reader) (map[string]any, error) {
	if strings.TrimSpace(file) == "" {
		return map[string]any{}, nil
	}
	return loadRequestBody(ctx, file, apiKeyStdin, stdin)
}

func connectionOptions(flags *globalFlags) app.CheckOptions {
	return app.CheckOptions{
		Context: flags.context, Endpoint: flags.endpoint, Timeout: flags.timeout,
		ContextSet: flags.contextSet, EndpointSet: flags.endpointSet,
		TimeoutSet: flags.timeoutSet, APIKeyStdin: flags.apiKeyStdin,
	}
}

func newContextCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	contextCommand := &cobra.Command{
		Use: "context", Short: i18n.T("Manage local contexts"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	contextCommand.AddCommand(newContextAdd(service, deps, flags))
	contextCommand.AddCommand(newContextUpdate(service, deps, flags))
	var discover bool
	list := &cobra.Command{
		Use: "list", Short: i18n.T("List local contexts"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectCredentialInput(flags); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) { return service.WithContext(cmd.Context()).ContextList(discover) })
		},
	}
	list.Flags().BoolVar(&discover, "discover", false, i18n.T("Also discover local LangBot Compose projects read-only"))
	contextCommand.AddCommand(list)
	contextCommand.AddCommand(newContextShow(service, deps, flags))
	contextCommand.AddCommand(newContextUse(service, deps, flags))
	contextCommand.AddCommand(newContextRemove(service, deps, flags))
	contextCommand.AddCommand(newContextCheck(service, deps, flags))
	return contextCommand
}

func newContextAdd(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var endpoint, apiKeyEnv, expected, timeout string
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: i18n.T("Add a local context"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectCredentialInput(flags); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			if cmd.Flags().Changed("api-key-env") && strings.TrimSpace(apiKeyEnv) == "" {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("api-key-env must not be empty")))
			}
			if cmd.Flags().Changed("timeout") && strings.TrimSpace(timeout) == "" {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("timeout must not be empty")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.WithContext(cmd.Context()).ContextAdd(args[0], endpoint, apiKeyEnv, expected, timeout)
			})
		},
	}
	cmd.Flags().StringVar(&endpoint, "endpoint", "", i18n.T("Service URL"))
	cmd.Flags().StringVar(&apiKeyEnv, "api-key-env", "", i18n.T("API Key environment variable name"))
	cmd.Flags().StringVar(&expected, "expect-workspace", "", i18n.T("Expected Workspace UUID"))
	cmd.Flags().StringVar(&timeout, "timeout", "", i18n.T("Default request timeout for this context"))
	return cmd
}

func newContextUpdate(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var endpoint, apiKeyEnv, expected, timeout string
	var clearCredential, clearBinding bool
	cmd := &cobra.Command{
		Use:   "update <name>",
		Short: i18n.T("Update a local context"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectCredentialInput(flags); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			if cmd.Flags().Changed("api-key-env") && strings.TrimSpace(apiKeyEnv) == "" {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("api-key-env must not be empty")))
			}
			if cmd.Flags().Changed("timeout") && strings.TrimSpace(timeout) == "" {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("timeout must not be empty")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.WithContext(cmd.Context()).ContextUpdate(args[0], endpoint, apiKeyEnv, expected, timeout,
					cmd.Flags().Changed("endpoint"), cmd.Flags().Changed("api-key-env"),
					cmd.Flags().Changed("expect-workspace"), cmd.Flags().Changed("timeout"), clearCredential, clearBinding)
			})
		},
	}
	cmd.Flags().StringVar(&endpoint, "endpoint", "", i18n.T("Service URL"))
	cmd.Flags().StringVar(&apiKeyEnv, "api-key-env", "", i18n.T("API Key environment variable name"))
	cmd.Flags().StringVar(&expected, "expect-workspace", "", i18n.T("Expected Workspace UUID"))
	cmd.Flags().StringVar(&timeout, "timeout", "", i18n.T("Default request timeout for this context"))
	cmd.Flags().BoolVar(&clearCredential, "clear-credential", false, i18n.T("Clear the saved credential source"))
	cmd.Flags().BoolVar(&clearBinding, "clear-binding", false, i18n.T("Clear expected Workspace binding"))
	return cmd
}

func newContextShow(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use: "show [name]", Short: i18n.T("Show context configuration; defaults to current environment"), Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.WithContext(cmd.Context()).ContextShow(name, app.CheckOptions{
					Context: flags.context, Endpoint: flags.endpoint, Timeout: flags.timeout,
					ContextSet: flags.contextSet, EndpointSet: flags.endpointSet, TimeoutSet: flags.timeoutSet,
					APIKeyStdin: flags.apiKeyStdin,
				})
			})
		},
	}
}

func newContextUse(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use: "use <name>", Short: i18n.T("Set the default context for subsequent commands"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectCredentialInput(flags); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) { return service.WithContext(cmd.Context()).ContextUse(args[0]) })
		},
	}
}

func newContextRemove(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use: "remove <name>", Short: i18n.T("Delete a local context"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectCredentialInput(flags); err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) { return service.WithContext(cmd.Context()).ContextRemove(args[0], yes) })
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, i18n.T("Confirm deletion"))
	return cmd
}

func newContextCheck(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use: "check [name]", Short: i18n.T("Check service connectivity"), Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.Check(cmd.Context(), app.CheckOptions{
					Name: name, All: all, Context: flags.context, Endpoint: flags.endpoint, Timeout: flags.timeout,
					ContextSet: flags.contextSet, EndpointSet: flags.endpointSet, TimeoutSet: flags.timeoutSet,
					APIKeyStdin: flags.apiKeyStdin,
				})
			})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, i18n.T("Check all contexts"))
	return cmd
}

func newStatusCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use: "status", Short: i18n.T("Show current environment status"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				options := connectionOptions(flags)
				options.LocalDir = flags.diagnosticDir
				options.Human = !flags.outputSet
				return service.Status(cmd.Context(), options)
			})
		},
	}
	cmd.Flags().StringVar(&flags.diagnosticDir, "dir", "", i18n.T("Local deployment directory"))
	return cmd
}

func newDoctorCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var region string
	cmd := &cobra.Command{
		Use: "doctor", Short: i18n.T("Diagnose the current environment"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				options := connectionOptions(flags)
				options.LocalDir = flags.diagnosticDir
				warnRegion(cmd, deps)
				options.Region = region
				return service.Doctor(cmd.Context(), options)
			})
		},
	}
	cmd.Flags().StringVar(&flags.diagnosticDir, "dir", "", i18n.T("Local deployment directory"))
	cmd.Flags().StringVar(&region, "region", "", i18n.T("Region: auto, cn or global"))
	return cmd
}

func localDoctorRecovery(checks []deploy.Check) (string, []string) {
	daemonUnavailable := false
	for _, check := range checks {
		if check.Status != "error" {
			continue
		}
		switch check.Name {
		case "docker_cli":
			return "Install the Docker CLI or add it to PATH, then verify its version", []string{"docker", "--version"}
		case "permission":
			return "Restore this user's access to the local Docker daemon, then verify it", []string{"docker", "info", "--format", "{{.ServerVersion}}"}
		case "docker_daemon":
			daemonUnavailable = true
		}
	}
	if daemonUnavailable {
		return "Check which Docker endpoint is selected and whether its local daemon is running", []string{"docker", "context", "ls"}
	}
	return "", nil
}

func newInstallCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var boxBackend string
	var dir, version, profile, project string
	var driver, name, region, pypiIndex, pythonMirror, imageRepository string
	var extras []string
	var yes bool
	var port, pluginDebugPort int
	var adapterPorts []string
	var dryRun bool
	cmd := &cobra.Command{
		Use: "install", Short: i18n.T("Install LangBot locally"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if flags.contextSet || flags.endpointSet || flags.apiKeyStdin {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("install does not accept context, endpoint or API Key")))
			}
			selected, selectedPort, err := installSelection(cmd.Context(), deps, driver, port, yes)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, result.New("input", err.Error()))
			}
			if dir == "" && deps.LocalDir == "" {
				dir, err = deploy.InstanceDir(name)
				if err != nil {
					return emitCommand(deps, flags, app.Result{}, result.New("input", err.Error()))
				}
			}
			boxBackend, err = installBoxSelection(deps, selected, dir, version, boxBackend, yes, dryRun)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, result.New("input", err.Error()))
			}
			if !cmd.Flags().Changed("project") && name != "default" {
				project = "langbot-" + strings.ToLower(name)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				warnRegion(cmd, deps)
				if pypiIndex == "" {
					pypiIndex, _ = deps.LookupEnv("LANGBOT_PYPI_INDEX")
				}
				return service.Install(cmd.Context(), app.InstallOptions{
					Driver: selected, Name: name, Region: region, PyPIIndex: pypiIndex, PythonMirror: pythonMirror, ImageRepository: imageRepository, Extras: extras,
					Dir: dir, Version: version, Profile: profile, Port: selectedPort, DryRun: dryRun, BoxBackend: boxBackend,
					Project: project, PluginDebugPort: &pluginDebugPort, AdapterPorts: adapterPorts,
					Timeout: flags.timeout, TimeoutSet: flags.timeoutSet,
				})
			})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", i18n.T("Local deployment directory"))
	cmd.Flags().StringVar(&driver, "driver", "", i18n.T("Deployment driver: native (recommended) or docker"))
	cmd.Flags().StringVar(&name, "name", "default", i18n.T("Instance name"))
	cmd.Flags().StringVar(&region, "region", "auto", i18n.T("Network region: auto, cn or global"))
	cmd.Flags().StringVar(&pypiIndex, "pypi-index", "", i18n.T("Python package index URL"))
	cmd.Flags().StringVar(&pythonMirror, "python-mirror", "", i18n.T("Managed Python download mirror"))
	cmd.Flags().StringVar(&imageRepository, "image-repository", "", i18n.T("Docker image registry"))
	cmd.Flags().StringSliceVar(&extras, "extra", nil, i18n.T("Optional dependencies: seekdb,milvus,valkey"))
	cmd.Flags().BoolVar(&yes, "yes", false, i18n.T("Skip interactive prompts"))
	cmd.Flags().StringVar(&version, "version", "", i18n.T("LangBot stable Release tag; defaults to the latest release"))
	cmd.Flags().StringVar(&profile, "profile", "basic", i18n.T("Deployment profile: basic, all or full"))
	cmd.Flags().StringVar(&boxBackend, "box-backend", "", i18n.T("Select Box backend: host, local, docker, nsjail, e2b or off"))
	cmd.Flags().IntVar(&port, "port", 5300, i18n.T("LangBot HTTP host port"))
	cmd.Flags().StringVar(&project, "project", deploy.DefaultComposeProject, i18n.T("Unique Compose project name; use different names for multiple instances"))
	cmd.Flags().IntVar(&pluginDebugPort, "plugin-debug-port", 5401, i18n.T("Plugin Runtime debug host port; 0 disables publishing"))
	cmd.Flags().StringSliceVar(&adapterPorts, "adapter-ports", []string{"2280-2285:2280-2285"}, i18n.T("Adapter HOST:CONTAINER mappings, equal-length ranges and comma-separated values supported; none disables publishing"))
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check prerequisites and print the installation plan only"))
	return cmd
}

func newAdoptCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var dir, file, project, profile string
	cmd := &cobra.Command{
		Use: "adopt", Short: i18n.T("Adopt an existing local Compose deployment"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if flags.contextSet {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("adopt uses an explicit endpoint and does not accept context")))
			}
			if !flags.endpointSet || strings.TrimSpace(file) == "" || strings.TrimSpace(project) == "" {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("adopt requires --endpoint, --file and --project")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.Adopt(cmd.Context(), app.AdoptOptions{
					Dir: dir, ComposeFile: file, ComposeProject: project, Endpoint: flags.endpoint, Profile: profile,
					Timeout: flags.timeout, TimeoutSet: flags.timeoutSet, APIKeyStdin: flags.apiKeyStdin,
				})
			})
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", i18n.T("lbctl deployment record directory"))
	cmd.Flags().StringVar(&file, "file", "", i18n.T("Compose file path"))
	cmd.Flags().StringVar(&project, "project", "", i18n.T("Compose project name"))
	cmd.Flags().StringVar(&profile, "profile", "basic", i18n.T("Deployment profile: basic, all or full"))
	return cmd
}

func newLifecycleCommand(service *app.Service, deps Dependencies, flags *globalFlags, action string) *cobra.Command {
	var name, dir string
	short := map[string]string{"start": i18n.T("Start a managed local deployment"), "stop": i18n.T("Stop a managed local deployment"), "restart": i18n.T("Restart a managed local deployment")}[action]
	command := &cobra.Command{
		Use: action, Short: short, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			options := app.LifecycleOptions{CheckOptions: connectionOptions(flags)}
			options.LocalName, options.LocalDir = name, dir
			return emitCall(deps, flags, func() (app.Result, error) {
				switch action {
				case "start":
					return service.Start(cmd.Context(), options)
				case "stop":
					return service.Stop(cmd.Context(), options)
				default:
					return service.Restart(cmd.Context(), options)
				}
			})
		},
	}
	command.Flags().StringVar(&name, "name", "", i18n.T("Local instance name"))
	command.Flags().StringVar(&dir, "dir", "", i18n.T("Local deployment directory"))
	return command
}

func newUpgradeCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var name, dir string
	var version string
	var dryRun, yes bool
	cmd := &cobra.Command{
		Use: "upgrade", Short: i18n.T("Safely upgrade a managed local deployment"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !dryRun && !yes {
				return emitCommand(deps, flags, app.Result{}, result.New("precondition", i18n.T("Upgrade stops and modifies the local deployment; explicitly pass --yes")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				options := connectionOptions(flags)
				options.LocalName, options.LocalDir = name, dir
				return service.Upgrade(cmd.Context(), app.UpgradeOptions{
					CheckOptions: options, Version: version, DryRun: dryRun, Yes: yes,
				})
			})
		},
	}
	cmd.Flags().StringVar(&version, "version", "", i18n.T("Target LangBot stable Release tag"))
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Check prerequisites and print the upgrade plan only"))
	cmd.Flags().BoolVar(&yes, "yes", false, i18n.T("Confirm shutdown, backup and upgrade"))
	cmd.Flags().StringVar(&name, "name", "", i18n.T("Local instance name"))
	cmd.Flags().StringVar(&dir, "dir", "", i18n.T("Local deployment directory"))
	var backupName, backupDir string
	backups := &cobra.Command{Use: "backups", Short: i18n.T("List recorded local upgrade backups without contacting services"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				options := connectionOptions(flags)
				options.LocalName, options.LocalDir = backupName, backupDir
				return service.UpgradeBackups(cmd.Context(), options)
			})
		},
	}
	backups.Flags().StringVar(&backupName, "name", "", i18n.T("Local instance name"))
	backups.Flags().StringVar(&backupDir, "dir", "", i18n.T("Local deployment directory"))
	cmd.AddCommand(backups)
	return cmd
}

func newUninstallCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var purgeData, yes bool
	var name, dir string
	cmd := &cobra.Command{
		Use: "uninstall", Short: i18n.T("Uninstall a managed local deployment"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !yes {
				return emitCommand(deps, flags, app.Result{}, result.New("precondition", i18n.T("Uninstall deletes managed containers and networks; explicitly pass --yes")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				options := connectionOptions(flags)
				options.LocalName, options.LocalDir = name, dir
				return service.Uninstall(cmd.Context(), app.UninstallOptions{
					CheckOptions: options, PurgeData: purgeData, Yes: yes,
				})
			})
		},
	}
	cmd.Flags().BoolVar(&purgeData, "purge-data", false, i18n.T("Also remove lbctl-managed data directories"))
	cmd.Flags().BoolVar(&yes, "yes", false, i18n.T("Confirm uninstall"))
	cmd.Flags().StringVar(&name, "name", "", i18n.T("Local instance name"))
	cmd.Flags().StringVar(&dir, "dir", "", i18n.T("Local deployment directory"))
	return cmd
}

func newLocalLogsCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var dir, serviceName, since string
	var tail int
	var follow bool
	cmd := &cobra.Command{
		Use: "logs", Short: i18n.T("Read managed local deployment logs"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			format := output.FormatDefault
			if flags.outputSet {
				format, _ = output.NormalizeFormat(flags.output)
			}
			options := app.LocalLogsOptions{
				CheckOptions: connectionOptions(flags), Service: serviceName, Tail: tail, Since: since, Follow: follow, Format: format,
			}
			options.LocalDir = dir
			if !follow {
				return emitCall(deps, flags, func() (app.Result, error) { return service.LocalLogs(cmd.Context(), options) })
			}
			if format == output.FormatYAML {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("logs --follow does not support YAML output")))
			}
			err := service.FollowLocalLogs(cmd.Context(), options)
			flags.exitCode = result.ExitCode(err)
			if err == nil {
				return nil
			}
			if format == output.FormatJSON {
				envelope := result.Envelope{OK: false, Error: result.AsError(err)}
				if encodeErr := json.NewEncoder(deps.Out).Encode(envelope); encodeErr != nil {
					fmt.Fprintln(deps.Err, i18n.T("Output failed"))
					flags.exitCode = 10
				}
				return nil
			}
			return emitCommand(deps, flags, app.Result{}, err)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", i18n.T("Local deployment directory"))
	cmd.Flags().StringVar(&serviceName, "service", "", i18n.T("Service name: langbot, langbot_plugin_runtime or langbot_box"))
	cmd.Flags().IntVar(&tail, "tail", 200, i18n.T("Last 1..5000 lines per container, or from the native Core log"))
	cmd.Flags().StringVar(&since, "since", "", i18n.T("Read logs only after the specified time"))
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, i18n.T("Follow logs"))
	return cmd
}

func newVersionCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var server bool
	cmd := &cobra.Command{
		Use: "version", Short: i18n.T("Show CLI version"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !server && hasConnectionOverride(flags) {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("Offline version does not accept connection overrides")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.Version(cmd.Context(), server, app.CheckOptions{
					Context: flags.context, Endpoint: flags.endpoint, Timeout: flags.timeout,
					ContextSet: flags.contextSet, EndpointSet: flags.endpointSet, TimeoutSet: flags.timeoutSet,
					APIKeyStdin: flags.apiKeyStdin,
				})
			})
		},
	}
	cmd.Flags().BoolVar(&server, "server", false, i18n.T("Also query the server version"))
	return cmd
}

func newRawCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use: "raw [method path]", Short: i18n.T("Only GET /api/v1/system/info is supported"), Args: cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("raw requires both method and path")))
			}
			if file == "-" && flags.apiKeyStdin {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("--file - cannot be combined with --api-key-stdin")))
			}
			if cmd.Flags().Changed("file") {
				return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("raw only accepts GET /api/v1/system/info without a request body")))
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				method, path := "GET", "/api/v1/system/info"
				if len(args) == 2 {
					method, path = args[0], args[1]
				}
				return service.RawInfo(cmd.Context(), app.CheckOptions{
					Context: flags.context, Endpoint: flags.endpoint, Timeout: flags.timeout,
					ContextSet: flags.contextSet, EndpointSet: flags.endpointSet, TimeoutSet: flags.timeoutSet,
					APIKeyStdin: flags.apiKeyStdin,
				}, method, path)
			})
		},
	}
	cmd.Flags().StringVar(&file, "file", "", i18n.T("raw does not accept a request body"))
	return cmd
}

func newAPICommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	command := &cobra.Command{Use: "api", Short: i18n.T("Call a registered HTTP operation"), Args: cobra.NoArgs}
	get := &cobra.Command{
		Use: "get <path>", Short: i18n.T("GET a path registered in lbctl using the current identity"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			operation, ok := api.ResolveOperation("GET", args[0])
			if !ok || operation.Method != http.MethodGet {
				err := result.New("incompatible", i18n.T("GET path is not registered"))
				err.Reason = "unregistered_path"
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.APIRequest(cmd.Context(), http.MethodGet, args[0], nil, connectionOptions(flags))
			})
		},
	}
	command.AddCommand(get)
	var file string
	post := &cobra.Command{
		Use: "post <path>", Short: i18n.T("Call a controlled POST endpoint"), Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			operation, ok := api.ResolveOperation("POST", args[0])
			if !ok || !operation.ReadOnly {
				return emitCommand(deps, flags, app.Result{}, result.New("incompatible", i18n.T("POST path is not registered")))
			}
			body, err := loadOptionalRequestBody(cmd.Context(), file, flags.apiKeyStdin, deps.In)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.APIRequest(cmd.Context(), http.MethodPost, args[0], body, connectionOptions(flags))
			})
		},
	}
	post.Flags().StringVar(&file, "file", "", i18n.T("JSON/YAML request body file; use - to read stdin"))
	command.AddCommand(post)
	return command
}

func newIdentityCommand(service *app.Service, deps Dependencies, flags *globalFlags, name string) *cobra.Command {
	return &cobra.Command{
		Use: name, Short: name + i18n.T(" (server-discovered)"), Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.WithContext(cmd.Context()).Identity(cmd.Context(), name, app.CheckOptions{
					Context: flags.context, Endpoint: flags.endpoint, Timeout: flags.timeout,
					ContextSet: flags.contextSet, EndpointSet: flags.endpointSet,
					TimeoutSet: flags.timeoutSet, APIKeyStdin: flags.apiKeyStdin,
				})
			})
		},
	}
}

// offlineCommand reports commands that must not read saved contexts to pick a session.
func offlineCommand(path string) bool {
	group, _, _ := strings.Cut(path, ".")
	return slices.Contains([]string{"lbctl", "run", "setup", "runtime", "schema", "version", "completion", "help", "context", "auth", "__complete", "__completeNoDesc"}, group)
}

func emitCommand(deps Dependencies, flags *globalFlags, value app.Result, err error) error {
	showNotice(deps, flags)
	flags.operationError = err
	flags.exitCode = emit(deps, flags, value, err)
	return nil
}

func emitCall(deps Dependencies, flags *globalFlags, call func() (app.Result, error)) error {
	noBrand, _ := deps.LookupEnv("LBCTL_NO_BRAND")
	if noBrand != "1" && flags.output != "json" && flags.output != "yaml" && (flags.commandPath == "install" || flags.commandPath == "upgrade") {
		progress.Brand(deps.Err)
	}
	showNotice(deps, flags)
	if flags.display != nil {
		flags.display.Step("Working")
	}
	value, err := call()
	if flags.display != nil {
		flags.display.Finish(err == nil)
	}
	return emitCommand(deps, flags, value, err)
}

func showNotice(deps Dependencies, flags *globalFlags) {
	if flags.notice == "" {
		return
	}
	if flags.noticeMachine {
		fmt.Fprint(deps.Err, flags.notice)
	} else {
		for _, line := range strings.Split(strings.TrimSpace(flags.notice), "\n") {
			progress.Dim(deps.Err, "ℹ "+line)
		}
		fmt.Fprintln(deps.Err)
	}
	flags.notice = ""
}

func emit(deps Dependencies, flags *globalFlags, value app.Result, callErr error) int {
	if callErr == nil {
		value, callErr = applyListView(value, flags.listView)
	}
	value = enrichResult(deps, flags, value, callErr)
	format := output.FormatDefault
	if flags.outputSet {
		if normalized, err := output.NormalizeFormat(flags.output); err == nil {
			format = normalized
		}
	} else if flags.commandPath == "schema" {
		format = output.FormatJSON
	}
	envelope := result.Envelope{OK: callErr == nil, Data: value.Data, Meta: value.Meta}
	if callErr != nil {
		envelope.Error = result.AsError(callErr)
	}
	var renderErr error
	if callErr == nil && flags.commandPath == "sysconfig.get" && flags.showConfigSecrets {
		renderErr = output.RenderSystemConfigWithSecrets(deps.Out, envelope, format)
	} else {
		renderErr = output.RenderCommand(deps.Out, envelope, format, flags.commandPath)
	}
	if renderErr != nil {
		fmt.Fprintln(deps.Err, i18n.T("Output failed"))
		return 10
	}
	return result.ExitCode(callErr)
}

func commandPath(cmd *cobra.Command) string {
	path := strings.TrimSpace(cmd.CommandPath())
	path = strings.TrimPrefix(path, "lbctl ")
	return strings.ReplaceAll(path, " ", ".")
}

func selectOutput(cmd *cobra.Command, flags *globalFlags) {
	if cmd == nil {
		return
	}
	flags.commandPath = commandPath(cmd)
	flags.outputSet = cmd.Flags().Changed("output")
}

func rejectCredentialInput(flags *globalFlags) error {
	if flags.apiKeyStdin {
		return result.New("input", i18n.T("This local context command does not accept --api-key-stdin"))
	}
	if flags.endpointSet || flags.contextSet || flags.timeoutSet {
		return result.New("input", i18n.T("This local context command does not accept connection overrides"))
	}
	return nil
}

func hasConnectionOverride(flags *globalFlags) bool {
	return flags.contextSet || flags.endpointSet || flags.timeoutSet || flags.apiKeyStdin
}

type listViewOptions struct{ key, filter string }

func resourceListKey(command string) string {
	return map[string]string{"bot.list": "bots", "pipeline.list": "pipelines", "provider.list": "providers", "model.list": "models", "knowledge-base.list": "bases", "plugin.list": "plugins", "skill.list": "skills", "mcp-server.list": "servers", "task.list": "tasks"}[command]
}

func configureListFilter(cmd *cobra.Command, flags *globalFlags) {
	key := resourceListKey(commandPath(cmd))
	if key == "" {
		return
	}
	var filter string
	cmd.Flags().StringVar(&filter, "filter", "", i18n.T("Filter by name or ID substring (client-side; does not reduce server transfer)"))
	original := cmd.RunE
	cmd.RunE = func(c *cobra.Command, args []string) error {
		flags.listView = listViewOptions{key: key, filter: filter}
		return original(c, args)
	}
}

func applyListView(value app.Result, options listViewOptions) (app.Result, error) {
	if options.key == "" || options.filter == "" || value.Data == nil {
		return value, nil
	}
	encoded, err := json.Marshal(value.Data)
	if err != nil {
		return value, result.New("internal", i18n.T("Unable to organize resource list"))
	}
	var data map[string]any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err = decoder.Decode(&data); err != nil {
		return value, result.New("internal", i18n.T("Invalid resource list format"))
	}
	total, matched, shown := 0, 0, 0
	selectRows := func(items []any) []any {
		rows := []any{}
		for _, item := range items {
			total++
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			match := options.filter == ""
			for _, field := range []string{"name", "display_name", "uuid", "id", "file_name"} {
				if raw, exists := row[field]; exists && strings.Contains(strings.ToLower(fmt.Sprint(raw)), strings.ToLower(options.filter)) {
					match = true
				}
			}
			if !match {
				continue
			}
			matched++
			rows = append(rows, item)
			shown++
		}
		return rows
	}
	switch items := data[options.key].(type) {
	case []any:
		data[options.key] = selectRows(items)
	case map[string]any:
		for _, kind := range []string{"llm", "embedding", "rerank"} {
			if rows, ok := items[kind].([]any); ok {
				items[kind] = selectRows(rows)
			}
		}
	default:
		return value, nil
	}
	if value.Meta == nil {
		value.Meta = map[string]any{}
	}
	value.Meta["list_selection"] = map[string]any{"scope": "client", "total": total, "matched": matched, "shown": shown}
	value.Data = data
	return value, nil
}

func enrichResult(deps Dependencies, flags *globalFlags, value app.Result, err error) app.Result {
	if flags.commandPath == "setup" || strings.HasPrefix(flags.commandPath, "run.") || flags.commandPath == "run" || flags.commandPath == "runtime" || strings.HasPrefix(flags.commandPath, "runtime.") || flags.commandPath == "schema" || flags.commandPath == "version" || strings.HasPrefix(flags.commandPath, "completion") {
		return value
	}
	meta := map[string]any{}
	for key, item := range value.Meta {
		meta[key] = item
	}
	path, pathErr := selectedConfigPath(deps, flags)
	if strings.HasPrefix(flags.commandPath, "context.") || flags.commandPath == "status" || flags.commandPath == "doctor" {
		if pathErr == nil {
			meta["config_file"] = path
		}
	}
	base := []string{"lbctl"}
	if pathErr == nil && (flags.config != "" || hasEnvironmentConfig(deps)) {
		base = append(base, "--config", path)
	}
	connect := append([]string(nil), base...)
	if flags.context != "" {
		connect = append(connect, "--context", flags.context)
	} else if name, ok := meta["context"].(string); ok && name != "" {
		connect = append(connect, "--context", name)
	}
	if endpoint, ok := meta["endpoint"].(string); flags.endpoint != "" && ok && endpoint != "" {
		connect = append(connect, "--endpoint", endpoint)
	}
	if _, err := time.ParseDuration(flags.timeout); flags.timeout != "" && err == nil {
		connect = append(connect, "--timeout", flags.timeout)
	}
	target := connect
	if flags.memberSession {
		connect = append(connect, "--as-member")
	} else if flags.apiKeyStdin {
		connect = append(connect, "--api-key-stdin")
	}
	steps := []map[string]any{}
	add := func(label string, prefix []string, args ...string) {
		if len(prefix) > len(target) && prefix[len(target)] == "--api-key-stdin" {
			label = fmt.Sprintf(i18n.T("%s (provide the same API Key again on stdin)"), label)
		}
		argv := append(append([]string(nil), prefix...), args...)
		steps = append(steps, map[string]any{"description": label, "argv": argv})
	}
	data, _ := value.Data.(map[string]any)
	diagnosed, _ := data["environment"].(app.ActiveEnvironment)
	failure := result.AsError(err)
	if checks, batch := data["checks"].([]map[string]any); flags.commandPath == "context.check" && batch && err != nil {
		for _, check := range checks {
			if name, ok := check["context"].(string); ok && name != "" && check["error"] != nil {
				add(i18n.T("Recheck the failed environment"), connect, "context", "check", "--", name)
			}
		}
	} else if err != nil && value.NextRead != nil {
		add(value.NextRead.Description, connect, value.NextRead.Args...)
	} else if flags.diagnosticDir != "" && failure != nil && (failure.Kind == "network" || failure.Kind == "permission" || diagnosed.Runtime.Management == "local_managed") {
		local := slices.Clone(base)
		if flags.timeout != "" {
			local = append(local, "--timeout", flags.timeout)
		}
		if flags.commandPath == "status" {
			add(i18n.T("Diagnose the current target"), local, "doctor", "--dir", flags.diagnosticDir)
		} else if checks, ok := data["checks"].([]deploy.Check); ok {
			label, argv := localDoctorRecovery(checks)
			if len(argv) != 0 {
				add(i18n.T(label), nil, argv...)
			} else {
				add(i18n.T("Read logs for this deployment"), local, "logs", "--dir", flags.diagnosticDir)
			}
		}
	} else if e := failure; e != nil {
		switch e.Kind {
		case "auth":
			if e.Type == "requires_member_session" || e.Type == "password_login_disabled" {
				add(i18n.T("Import a valid member session"), target, "auth", "set-token", "--stdin")
			} else {
				add(i18n.T("Verify credentials for the current target"), connect, "whoami")
			}
		case "permission", "incompatible":
			if e.Reason == "unregistered_path" {
				add(i18n.T("Show command help"), []string{"lbctl"}, append(strings.Split(flags.commandPath, "."), "--help")...)
				break
			}
			add(i18n.T("Show capabilities and permissions supported by current target"), connect, "capabilities")
		case "precondition":
			if flags.commandPath == "mcp-server.test" && data["business_validation"] == "target_disabled" {
				add(i18n.T("Show MCP draft testing examples"), base, "mcp-server", "test", "--help")
			} else if flags.commandPath == "install" {
				label := i18n.T("Check installation prerequisites and arguments")
				if data["step"] == "check_ports" {
					label = i18n.T("Free conflicting ports, or change the HTTP port with --port")
					if port := data["conflict_port"]; port == 5401 || port == 5410 {
						label = i18n.T("Free ports 5401/5410, or use --driver docker")
					}
				}
				add(label, base, "install", "--help")
			} else if e.Message == i18n.T("Server has not explicitly confirmed support for this operation") || e.Message == i18n.T("Server explicitly does not support this operation") {
				add(i18n.T("Show capabilities supported by current target"), connect, "capabilities")
			} else if e.Reason == "workspace_unbound" {
				add(i18n.T("This account can access several Workspaces; list them, then select one once with context update --expect-workspace"), target, "workspace", "list")
			} else if data["readiness"] == nil {
				add(i18n.T("Check target and Workspace binding"), target, "context", "show")
			}
		case "server":
			if id, ok := data["task_id"].(string); ok && id != "" && (e.Type == "wait_timeout" || e.Type == "wait_cancelled") {
				add(i18n.T("Query a submitted task without resubmitting"), connect, "task", "get", id)
			}
		case "network", "result_unknown":
			if id, ok := data["task_id"].(string); ok && id != "" {
				add(i18n.T("Query a submitted task without resubmitting"), connect, "task", "get", id)
			} else if id, ok := data["uuid"].(string); ok && id != "" && strings.HasPrefix(flags.commandPath, "bot.") {
				add(i18n.T("Read back resource to confirm the result"), connect, "bot", "get", id)
			} else {
				add(i18n.T("Diagnose the current target"), connect, "doctor")
			}
		case "input":
			path := flags.commandPath
			if path == "lbctl" {
				path = ""
			}
			add(i18n.T("Show argument and request body examples"), base, append(strings.Fields(strings.ReplaceAll(path, ".", " ")), "--help")...)
		case "not_found":
			family := strings.Split(flags.commandPath, ".")[0]
			if resourceListKey(family+".list") != "" {
				add(i18n.T("List resources on the current target"), connect, family, "list")
			}
		}
		if flags.commandPath == "install" {
			if retry, ok := data["retry_argv"].([]string); ok {
				add(i18n.T("Fix the failed step and retry installation"), base, retry...)
			}
			if rollback, ok := data["rollback_argv"].([]string); ok {
				add(i18n.T("Uninstall services and preserve data"), base, rollback...)
			}
		}
		if flags.commandPath == "upgrade" {
			steps = nil
			if retry, ok := data["retry_argv"].([]string); ok {
				add(i18n.T("After fixing the backup, check whether this upgrade can continue"), base, retry...)
			} else {
				step, _ := data["step"].(string)
				label, command := upgradeRecovery(step)
				args := []string{command}
				prefix := base
				if endpoint, ok := data["recovery_endpoint"].(string); ok && endpoint != "" && command != "upgrade" {
					prefix = append(append([]string(nil), base...), "--endpoint", endpoint)
				}
				if command == "upgrade" {
					args = append(args, "--help")
				}
				add(i18n.T(label), prefix, args...)
			}
		}
	} else {
		switch flags.commandPath {
		case "context.add", "context.update":
			if name, ok := data["name"].(string); ok {
				add(i18n.T("Select this environment"), base, "context", "use", name)
			}
		case "context.use":
			add(i18n.T("Check the selected instance"), base, "status")
		case "context.remove":
			add(i18n.T("Show remaining environments"), base, "context", "list")
		case "plugin.install.github":
			if data["step"] == "completed" && data["enabled"] != true {
				add(i18n.T("Find the installed plugin's author, name and approval status"), connect, "plugin", "list")
			}
		case "plugin.get":
			plugin, _ := data["plugin"].(map[string]any)
			author, _ := plugin["author"].(string)
			name, _ := plugin["name"].(string)
			if api.ValidateResourceID(author) == nil && api.ValidateResourceID(name) == nil {
				identifiers := []string{author, name}
				if strings.HasPrefix(author, "-") || strings.HasPrefix(name, "-") {
					identifiers = append([]string{"--"}, identifiers...)
				}
				kinds, _ := plugin["component_kinds"].([]string)
				switch {
				case plugin["pending_confirmation"] == true || plugin["status"] == "pending_confirmation":
					add(i18n.T("Review plugin permissions"), connect, append([]string{"plugin", "permissions", "get"}, identifiers...)...)
				case plugin["enabled"] == true && slices.Contains(kinds, "Webhook"):
					add(i18n.T("Show this plugin's webhook URLs"), connect, append([]string{"plugin", "webhooks"}, identifiers...)...)
				}
			}
		}
		if data["submitted"] == true && data["step"] != "completed" {
			if id, ok := data["task_id"].(string); ok && id != "" {
				add(i18n.T("Track task progress"), connect, "task", "get", id, "--wait")
			}
		}
	}
	if flags.commandPath == "agent.runs.watch" && err != nil && result.AsError(err).Kind != "input" && data["last_sequence"] != nil {
		processor, _ := data["processor_id"].(string)
		run, _ := data["run_id"].(string)
		if processor != "" && run != "" {
			add(i18n.T("Resume observing Agent run events"), connect, "agent", "runs", "watch", processor, run, "--after-sequence", fmt.Sprint(data["last_sequence"]))
		}
	}
	if flags.commandPath == "monitoring.watch" && err != nil && data["start_time"] != nil {
		arguments := []string{"monitoring", "watch", "--bot", fmt.Sprint(data["bot_id"]), "--start-time", fmt.Sprint(data["start_time"]), "--poll-interval", fmt.Sprint(data["poll_interval"]), "--max-pages", fmt.Sprint(data["max_pages"]), "--max-details", fmt.Sprint(data["max_details"])}
		if flags.output != "" {
			arguments = append(arguments, "-o", flags.output)
		}
		add(i18n.T("Resume observing Bot executions"), connect, arguments...)
	}
	if workflow, ok := meta["workflow_uuid"].(string); flags.commandPath == "workflow.test" && err != nil && ok {
		steps = nil
		if execution, _ := data["execution_uuid"].(string); executionReceiptID(execution) {
			add(i18n.T("Inspect this workflow execution"), connect, "workflow", "executions", "get", workflow, execution)
		} else {
			add(i18n.T("Inspect recent workflow executions"), connect, "workflow", "executions", "list", workflow)
		}
	}
	if flags.commandPath == "assistant.chat" {
		if id, ok := data["conversation_id"].(string); ok && id != "" {
			add(i18n.T("Inspect the latest conversation"), connect, "assistant", "chat", id, "-o", "json")
			if data["status"] == "choice" && err == nil {
				args := []string{"assistant", "chat", id, "--revision", fmt.Sprint(data["revision"])}
				plan, _ := data["choice_plan"].(map[string]any)
				fields, _ := plan["fields"].([]any)
				for _, raw := range fields {
					field, _ := raw.(map[string]any)
					args = append(args, "--choose", fmt.Sprint(field["key"])+"=")
				}
				add(i18n.T("Fill in a listed option ID after each = before running"), connect, append(args, "--yes")...)
				steps[len(steps)-1]["requires_input"] = true
			}
			if data["status"] == "approval" {
				for _, decision := range []string{"approve", "reject"} {
					add(i18n.T("Review the pending batch"), connect, "assistant", "chat", id, "--"+decision, "--revision", fmt.Sprint(data["revision"]), "--yes")
				}
			}
		} else if data["action"] == "create" {
			add(i18n.T("List Assistant conversations"), connect, "assistant", "list")
		}
	}
	if flags.commandPath == "plugin.upgrade" && data["readiness"] != nil && err != nil {
		author, _ := data["author"].(string)
		name, _ := data["name"].(string)
		add(i18n.T("Inspect the installed plugin"), connect, "plugin", "get", author, name)
		if data["readiness"] == "pending_confirmation" {
			add(i18n.T("Review plugin permissions"), connect, "plugin", "permissions", "get", author, name)
		}
	}
	if (flags.commandPath == "plugin.get" || flags.commandPath == "plugin.restore") && err == nil && flags.endpoint == "" {
		plugin, _ := data["plugin"].(map[string]any)
		author, _ := plugin["author"].(string)
		name, _ := plugin["name"].(string)
		if api.ValidateResourceID(author) == nil && api.ValidateResourceID(name) == nil {
			ids := []string{author, name}
			if strings.HasPrefix(author, "-") || strings.HasPrefix(name, "-") {
				ids = append([]string{"--"}, ids...)
			}
			if flags.commandPath == "plugin.get" && plugin["status"] == "tombstoned" {
				steps = nil
				add(i18n.T("Preview restoring this Plugin"), connect, append([]string{"plugin", "restore", "--dry-run"}, ids...)...)
			} else if flags.commandPath == "plugin.restore" && data["pending_confirmation"] == true {
				add(i18n.T("Review plugin permissions"), connect, append([]string{"plugin", "permissions", "get"}, ids...)...)
			}
		}
	}
	if len(steps) > 0 {
		meta["next_steps"] = steps
	}
	if len(meta) > 0 {
		value.Meta = meta
	}
	return value
}

func hasEnvironmentConfig(deps Dependencies) bool {
	_, ok := deps.LookupEnv("LANGBOT_CONFIG")
	return ok
}

func newSkillPushCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var directory, revision string
	var dryRun bool
	command := &cobra.Command{
		Use: "push <name>", Short: i18n.T("Publish a complete local Skill directory"), Args: cobra.ExactArgs(1),
		Example: "  lbctl skill get demo -o json\n  lbctl skill push demo --dir ./demo --base-revision <revision> --dry-run\n  lbctl skill push demo --dir ./demo --base-revision <revision>",
		RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				return service.SkillPush(cmd.Context(), args[0], directory, revision, dryRun, connectionOptions(flags))
			})
		},
	}
	command.Flags().StringVar(&directory, "dir", "", i18n.T("Local Skill directory; packaged as ZIP before upload"))
	command.Flags().StringVar(&revision, "base-revision", "", i18n.T("Reviewed revision required for complete package replacement"))
	command.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Validate the package and preview added, modified and deleted files"))
	_ = command.MarkFlagRequired("dir")
	_ = command.MarkFlagRequired("base-revision")
	return command
}

func newSkillRevisionsCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	const operation = "skill.revision.list"
	var limit int
	var after string
	command := &cobra.Command{
		Use: "revisions <name>", Short: i18n.T("List retained Skill revisions"), Args: cobra.ExactArgs(1),
		Long:    i18n.T("List one page of retained revisions in SHA order. The timestamp records when Core first stored that content, including imports."),
		Example: "  lbctl skill revisions demo\n  lbctl skill revisions demo --after-revision <next_after_revision>\n  lbctl skill restore demo --revision <revision> --base-revision <current_revision> --dry-run",
		RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				name := args[0]
				if err := api.ValidateResourceID(name); err != nil {
					return app.Result{}, err
				}
				if name != strings.TrimSpace(name) {
					return app.Result{}, result.New("input", i18n.T("Skill name cannot have leading or trailing whitespace"))
				}
				if limit < 1 || limit > 100 {
					return app.Result{}, result.New("input", i18n.T("--limit must be between 1 and 100"))
				}
				body := map[string]any{"skill_name": name, "limit": limit}
				if cmd.Flags().Changed("after-revision") {
					if !api.ValidSkillRevision(after) {
						return app.Result{}, result.New("input", i18n.T("--after-revision requires sha256: followed by 64 lowercase hexadecimal digits"))
					}
					body["after_revision"] = after
				}
				session, err := service.OpenOperations(cmd.Context(), connectionOptions(flags), false)
				if err != nil {
					return app.Result{}, err
				}
				if err := session.Authorize(friendlyOperationDetails[operation].description()); err != nil {
					return session.Result(nil), err
				}
				value, err := session.Client.OperationCall(cmd.Context(), session.Target, operation, body)
				if err != nil {
					failure := result.AsError(err)
					switch {
					case failure.HTTPStatus == 404 && failure.ServerCode == "unknown_operation":
						failure.Kind, failure.Type, failure.Message = "incompatible", "incompatible", i18n.T("This Core version does not provide Skill revision history")
					case failure.HTTPStatus == 501 && failure.ServerCode == "skill_revision_listing_unavailable":
						failure.Kind, failure.Type, failure.Message = "incompatible", "incompatible", i18n.T("This Core storage backend cannot list retained Skill revisions")
					}
					return session.Result(nil), failure
				}
				if !validSkillRevisionPage(value, name, after, limit) {
					return session.Result(nil), result.New("incompatible", i18n.T("Core returned an invalid page of Skill revisions"))
				}
				return session.Result(value), nil
			})
		},
	}
	command.Flags().IntVar(&limit, "limit", 25, i18n.T("Maximum revisions per page (1-100)"))
	command.Flags().StringVar(&after, "after-revision", "", i18n.T("Continue after the next_after_revision from the preceding page"))
	return command
}

func validSkillRevisionPage(value any, name, after string, limit int) bool {
	page, _ := value.(map[string]any)
	current, _ := page["current_revision"].(string)
	rows, ok := page["revisions"].([]any)
	if page["skill_name"] != name || !api.ValidSkillRevision(current) || !ok || len(rows) > limit {
		return false
	}
	last := after
	for _, item := range rows {
		row, _ := item.(map[string]any)
		revision, _ := row["revision"].(string)
		recorded, _ := row["first_recorded_at"].(string)
		if !api.ValidSkillRevision(revision) || revision <= last || recorded == "" {
			return false
		}
		last = revision
	}
	next, exists := page["next_after_revision"]
	return exists && (next == nil || len(rows) > 0 && next == last)
}

func newSkillRestoreCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	var revision, baseRevision string
	var dryRun, yes bool
	command := &cobra.Command{
		Use: "restore <name>", Short: i18n.T("Restore a retained Skill package revision"), Args: cobra.ExactArgs(1),
		Example: "  lbctl skill restore demo --revision <previous> --base-revision <current> --dry-run\n  lbctl skill restore demo --revision <previous> --base-revision <current> --yes",
		RunE: func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				if !dryRun && !yes {
					return app.Result{}, result.New("input", i18n.T("Restoring a Skill requires --yes"))
				}
				return service.SkillRestore(cmd.Context(), args[0], revision, baseRevision, dryRun, connectionOptions(flags))
			})
		},
	}
	command.Flags().StringVar(&revision, "revision", "", i18n.T("Retained Skill revision to restore"))
	command.Flags().StringVar(&baseRevision, "base-revision", "", i18n.T("Reviewed revision required for complete package replacement"))
	command.Flags().BoolVar(&dryRun, "dry-run", false, i18n.T("Validate the package and preview added, modified and deleted files"))
	command.Flags().BoolVar(&yes, "yes", false, i18n.T("Confirm restoring the reviewed Skill revision"))
	_ = command.MarkFlagRequired("revision")
	_ = command.MarkFlagRequired("base-revision")
	return command
}

func warnRegion(cmd *cobra.Command, deps Dependencies) {
	if value, _ := deps.LookupEnv("LANGBOT_REGION"); value != "" || cmd.Flags().Changed("region") {
		fmt.Fprintln(deps.Err, i18n.T("Region is deprecated; sources are now selected by speed"))
	}
}
