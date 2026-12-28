package command

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/requestbody"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
)

type documentAction struct {
	name, summary string
	required      []string
}

var documentActions = []documentAction{
	{"get", i18n.Source("Read the latest Markdown and version"), nil},
	{"versions", i18n.Source("List document revisions, newest first"), nil},
	{"version", i18n.Source("Read one historical Markdown revision"), nil},
	{"create", i18n.Source("Create and index a Markdown document"), []string{"name", "file"}},
	{"edit", i18n.Source("Replace one unique text match in the current revision"), []string{"expected-version", "file"}},
	{"save", i18n.Source("Replace the complete Markdown and publish a revision"), []string{"expected-version", "file"}},
	{"restore", i18n.Source("Publish a historical revision as a new version"), []string{"expected-version"}},
}

func init() {
	for _, action := range documentActions {
		ops := operationIDs(preconditionID("operation.invoke"), "knowledge.document."+action.name)
		meta := readMeta(ops...)
		if action.required != nil {
			meta = writeMeta(ops, schemaWriteOptions{RequiresYes: true, SupportsDryRun: true, RequiredFlags: action.required})
			if action.name != "create" {
				meta.Operations = append(meta.Operations, conditionalID("knowledge.document.get", flagEquals("dry-run", true)))
			}
		}
		schemaMetaByName["knowledge-base.document."+action.name] = meta
	}
}

func newKnowledgeDocumentCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	root := &cobra.Command{Use: "document", Short: i18n.T("Manage versioned Markdown in a knowledge base"), Args: cobra.NoArgs}
	for _, action := range documentActions {
		var opts documentOptions
		write := action.required != nil
		use := action.name + " <kb-id>"
		if action.name != "create" {
			use += " <file-id>"
		}
		if action.name == "version" || action.name == "restore" {
			use += " <version>"
		}
		cmd := &cobra.Command{Use: use, Short: i18n.T(action.summary), Args: cobra.ExactArgs(len(strings.Fields(use)) - 1)}
		if write {
			cmd.Flags().BoolVar(&opts.yes, "yes", false, i18n.T("Confirm write"))
			cmd.Flags().BoolVar(&opts.dryRun, "dry-run", false, i18n.T("Check prerequisites without writing"))
			if action.name == "create" {
				cmd.Flags().StringVar(&opts.name, "name", "", i18n.T("Markdown document name"))
			} else {
				cmd.Flags().IntVar(&opts.expected, "expected-version", 0, i18n.T("Current version returned by kb document get"))
			}
			switch action.name {
			case "edit":
				cmd.Flags().StringVar(&opts.file, "file", "", i18n.T("JSON/YAML with old_text and new_text. Use - for stdin"))
				cmd.Example = "  lbctl kb document get <kb-id> <file-id> -o json\n  lbctl kb document edit <kb-id> <file-id> --expected-version 3 --file change.json --yes"
			case "create", "save":
				cmd.Flags().StringVar(&opts.file, "file", "", i18n.T("UTF-8 Markdown file. Use - for stdin"))
			}
		}
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			return emitCall(deps, flags, func() (app.Result, error) {
				ctx := cmd.Context()
				body, err := opts.input(ctx, action.name, args, flags, deps)
				if err != nil {
					return app.Result{}, err
				}
				session, err := service.OpenOperations(ctx, connectionOptions(flags), false)
				if err != nil {
					return app.Result{}, err
				}
				permission := "resource.view"
				if write {
					permission = "resource.manage"
				}
				if err := session.Authorize(map[string]any{"permission": permission, "side_effect": write}); err != nil {
					return session.Result(nil), err
				}
				if opts.dryRun {
					return opts.preview(ctx, session, action.name, body)
				}
				if write {
					if err := confirmOperationContext(ctx, deps, opts.yes, opts.file == "-" || flags.apiKeyStdin); err != nil {
						return session.Result(nil), err
					}
				}
				raw, err := session.Client.OperationCall(ctx, session.Target, "knowledge.document."+action.name, body)
				if err != nil {
					return session.Result(nil), documentError(err)
				}
				if !write {
					return session.Result(raw), nil
				}
				// Core returns the committed revision. Avoid echoing the complete document on writes.
				receipt, _ := raw.(map[string]any)
				id, _ := receipt["file_id"].(string)
				if api.ValidateResourceID(id) != nil || (action.name != "create" && id != body["file_id"]) || receipt["version"] != json.Number(strconv.Itoa(opts.expected+1)) {
					return session.Result(nil), result.New("result_unknown", i18n.T("Unexpected revision receipt. Check document history before retrying"))
				}
				return session.Result(map[string]any{"file_id": id, "version": receipt["version"], "created_at": receipt["created_at"]}), nil
			})
		}
		root.AddCommand(cmd)
	}
	return root
}

func loadDocumentRequest(ctx context.Context, file string, flags *globalFlags, deps Dependencies) (map[string]any, error) {
	if err := requestbody.ValidateSources(file, flags.apiKeyStdin); err != nil {
		return nil, err
	}
	data, err := requestbody.LoadTextLimit(ctx, file, deps.In, api.MaxKnowledgeRequestBytes)
	if err != nil {
		return nil, err
	}
	return requestbody.Parse(file, []byte(data))
}

type documentOptions struct {
	file, name  string
	expected    int
	yes, dryRun bool
}

func (opts documentOptions) input(ctx context.Context, action string, args []string, flags *globalFlags, deps Dependencies) (map[string]any, error) {
	if err := api.ValidateResourceID(args[0]); err != nil {
		return nil, err
	}
	body := map[string]any{"kb_uuid": args[0]}
	if len(args) > 1 {
		if err := api.ValidateResourceID(args[1]); err != nil {
			return nil, err
		}
		body["file_id"] = args[1]
	}
	if len(args) > 2 {
		version, err := strconv.Atoi(args[2])
		if err != nil || version < 1 {
			return nil, result.New("input", i18n.T("Version must be a positive integer"))
		}
		body["version"] = version
	}
	switch action {
	case "create":
		if strings.TrimSpace(opts.name) == "" {
			return nil, result.New("input", i18n.T("Provide a Markdown document name with --name"))
		}
		body["name"] = opts.name
	case "save", "edit", "restore":
		if opts.expected < 1 {
			return nil, result.New("input", i18n.T("Provide a positive --expected-version from kb document get"))
		}
		body["expected_version"] = opts.expected
	}
	switch action {
	case "create", "save":
		if err := requestbody.ValidateSources(opts.file, flags.apiKeyStdin); err != nil {
			return nil, err
		}
		markdown, err := requestbody.LoadTextLimit(ctx, opts.file, deps.In, api.MaxKnowledgeMarkdownBytes)
		if err != nil {
			return nil, err
		}
		if !utf8.ValidString(markdown) || strings.ContainsRune(markdown, 0) {
			return nil, result.New("input", i18n.T("Markdown must be UTF-8 without NUL characters"))
		}
		body["markdown"] = markdown
	case "edit":
		change, err := loadDocumentRequest(ctx, opts.file, flags, deps)
		if err != nil {
			return nil, err
		}
		old, hasOld := change["old_text"].(string)
		replacement, hasNew := change["new_text"].(string)
		if len(change) != 2 || !hasOld || !hasNew || strings.TrimSpace(old) == "" || old == replacement || strings.ContainsRune(old, 0) || strings.ContainsRune(replacement, 0) {
			return nil, result.New("input", i18n.T("Provide only old_text and new_text as distinct strings with nonblank old_text"))
		}
		body["old_text"], body["new_text"] = old, replacement
	}
	return body, nil
}

func (opts documentOptions) preview(ctx context.Context, session *app.OperationSession, action string, body map[string]any) (app.Result, error) {
	data := map[string]any{"dry_run": true, "operation": "knowledge.document." + action, "kb_uuid": body["kb_uuid"]}
	if action == "create" {
		data["name"] = body["name"]
		return session.Result(data), nil
	}
	if err := session.Authorize(map[string]any{"permission": "resource.view"}); err != nil {
		return session.Result(nil), err
	}
	raw, err := session.Client.OperationCall(ctx, session.Target, "knowledge.document.get", map[string]any{"kb_uuid": body["kb_uuid"], "file_id": body["file_id"]})
	if err != nil {
		return session.Result(nil), documentError(err)
	}
	doc, _ := raw.(map[string]any)
	text, ok := doc["markdown"].(string)
	if !ok || doc["file_id"] != body["file_id"] {
		return session.Result(nil), result.New("incompatible", i18n.T("Invalid knowledge document response"))
	}
	data["file_id"], data["version"] = body["file_id"], doc["version"]
	if doc["version"] != json.Number(strconv.Itoa(opts.expected)) {
		return session.Result(data), result.New("precondition", i18n.T("Read the latest document and check the version and unique match before retrying"))
	}
	if action == "edit" {
		old := body["old_text"].(string)
		if index := strings.Index(text, old); index < 0 || index != strings.LastIndex(text, old) {
			return session.Result(data), result.New("precondition", i18n.T("old_text must match exactly once"))
		}
	}
	if action == "restore" {
		data["restore_version"] = body["version"]
	}
	return session.Result(data), nil
}

func documentError(err error) error {
	failure := result.AsError(err)
	switch failure.ServerCode {
	case "knowledge_document_conflict":
		failure.Kind, failure.Type = "precondition", "precondition"
		failure.Message = i18n.T("Read the latest document and check the version and unique match before retrying")
	case "unknown_operation":
		failure.Kind, failure.Type = "incompatible", "incompatible"
		failure.Message = i18n.T("This Core version does not support the requested knowledge document operation")
	}
	return failure
}
