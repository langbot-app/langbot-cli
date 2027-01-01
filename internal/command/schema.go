package command

import (
	"encoding/csv"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const commandSchemaVersion = 1

type schemaCommandMeta struct {
	Operations           []schemaOperation
	Mutating             bool
	Destructive          bool
	RequiresYes          bool
	RequiresConnection   bool
	RequiresSavedContext bool
	RequiresWorkspace    bool
	SupportsDryRun       bool
	SupportsWait         bool
	RequiredFlags        map[string]bool
	RequiredOneOf        [][]string
	FlagApplicability    map[string]schemaFlagApplicability
	InputConflicts       []schemaConflict
	ConditionalOutputs   []schemaConditionalOutput
	ArgumentMin          *int
	ArgumentMax          *int
	ArgumentAllowed      []int
}

type schemaConditionalOutput struct {
	When     *schemaCondition `json:"when"`
	Format   string           `json:"format"`
	Encoding string           `json:"encoding"`
}

type schemaConflict struct {
	Operands []schemaOperand `json:"operands"`
	Reason   string          `json:"reason"`
}

type schemaOperand struct {
	Flag     string `json:"flag,omitempty"`
	Argument string `json:"argument,omitempty"`
	Present  bool   `json:"present,omitempty"`
	Equals   any    `json:"equals,omitempty"`
}

type schemaFlagApplicability struct {
	Status string           `json:"status"`
	When   *schemaCondition `json:"when,omitempty"`
	Reason string           `json:"reason,omitempty"`
}

type schemaCondition struct {
	Flag      string   `json:"flag,omitempty"`
	Equals    any      `json:"equals,omitempty"`
	OneOf     []string `json:"one_of,omitempty"`
	Absent    bool     `json:"absent,omitempty"`
	Present   bool     `json:"present,omitempty"`
	Argument  string   `json:"argument,omitempty"`
	NotEquals any      `json:"not_equals,omitempty"`
}

type schemaOperation struct {
	ID       string           `json:"id,omitempty"`
	Template string           `json:"template,omitempty"`
	Values   []string         `json:"values,omitempty"`
	Role     string           `json:"role,omitempty"`
	When     *schemaCondition `json:"when,omitempty"`
}

type schemaDocument struct {
	SchemaVersion        int               `json:"schema_version"`
	CLIVersion           string            `json:"cli_version"`
	Commands             []schemaCommand   `json:"commands"`
	ExitCodes            map[string]int    `json:"exit_codes"`
	ExitCodeDescriptions map[string]string `json:"exit_code_descriptions"`
}

type schemaCommand struct {
	Examples              string                    `json:"examples,omitempty"`
	Name                  string                    `json:"name"`
	Path                  []string                  `json:"path"`
	Summary               string                    `json:"summary"`
	Executable            bool                      `json:"executable"`
	Aliases               []string                  `json:"aliases,omitempty"`
	Arguments             schemaArguments           `json:"arguments"`
	Flags                 []schemaFlag              `json:"flags"`
	Operations            []schemaOperation         `json:"operations"`
	Mutating              bool                      `json:"mutating"`
	Destructive           bool                      `json:"destructive"`
	RequiresYes           bool                      `json:"requires_yes"`
	RequiresConnection    bool                      `json:"requires_connection"`
	RequiresSavedContext  bool                      `json:"requires_saved_context"`
	RequiresWorkspaceBind bool                      `json:"requires_workspace_binding"`
	SupportsDryRun        bool                      `json:"supports_dry_run"`
	SupportsWait          bool                      `json:"supports_wait"`
	InputConflicts        []schemaConflict          `json:"input_conflicts,omitempty"`
	RequiredOneOf         [][]string                `json:"required_one_of,omitempty"`
	DefaultOutput         string                    `json:"default_output"`
	MachineOutputs        []string                  `json:"machine_outputs"`
	OutputEnvelope        string                    `json:"output_envelope,omitempty"`
	ConditionalOutputs    []schemaConditionalOutput `json:"conditional_outputs,omitempty"`
}

type schemaArguments struct {
	Min          int              `json:"min"`
	Max          int              `json:"max"`
	AllowedCount []int            `json:"allowed_count,omitempty"`
	Items        []schemaArgument `json:"items"`
}

type schemaArgument struct {
	Pattern  string `json:"pattern,omitempty"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
}

type schemaFlag struct {
	Name          string                   `json:"name"`
	Shorthand     string                   `json:"shorthand,omitempty"`
	Type          string                   `json:"type"`
	Default       any                      `json:"default,omitempty"`
	Required      bool                     `json:"required"`
	Scope         string                   `json:"scope"`
	Usage         string                   `json:"usage,omitempty"`
	Applicability *schemaFlagApplicability `json:"applicability,omitempty"`
	Enum          []string                 `json:"enum,omitempty"`
}

var placeholderPattern = regexp.MustCompile(`(<[^>]+>|\[[^]]+\])`)

var migrateLocalFlag = schemaFlagApplicability{Status: "rejected", Reason: i18n.Source(migrateLocalTargets)}

var schemaMetaByName = map[string]schemaCommandMeta{
	"list": {FlagApplicability: map[string]schemaFlagApplicability{
		"context":       {Status: "rejected", Reason: "list reads local instances"},
		"endpoint":      {Status: "rejected", Reason: "list reads local instances"},
		"api-key-stdin": {Status: "rejected", Reason: "list reads local instances"},
	}},
	"knowledge-engine.list":             readMeta(operationIDs("knowledge_engine.list")...),
	"knowledge-engine.creation-schema":  readMeta(operationIDs("knowledge_engine.creation_schema")...),
	"knowledge-engine.retrieval-schema": readMeta(operationIDs("knowledge_engine.retrieval_schema")...),
	"knowledge-parser.list":             readMeta(operationIDs("knowledge_parser.list")...),
	"pipeline.extensions.get":           readMeta(operationIDs("pipeline.extensions.get")...),
	"pipeline.extensions.update":        writeMeta(operationIDs("pipeline.extensions.update"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("pipeline.extensions.get")}}),
	"pipeline.run":                      writeMeta(operationIDs("pipeline.run"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"message"}, Preconditions: []schemaOperation{preconditionID("pipeline.get")}}),
	"monitoring.messages":               readMeta(operationIDs("monitoring.messages")...),
	"monitoring.trace":                  readMetaWithFlags(operationIDs("monitoring.messages", "monitoring.executions", "monitoring.execution.detail", "monitoring.llm_calls", "monitoring.tool_calls", "monitoring.errors", preconditionID("operation.invoke")), "bot", "session"),
	"monitoring.llm-calls":              readMeta(operationIDs("monitoring.llm_calls")...),
	"monitoring.tool-calls":             readMeta(operationIDs("monitoring.tool_calls")...),
	"monitoring.embedding-calls":        readMeta(operationIDs("monitoring.embedding_calls")...),
	"monitoring.sessions":               readMeta(operationIDs("monitoring.sessions")...),
	"monitoring.errors":                 readMeta(operationIDs("monitoring.errors")...),
	"monitoring.message":                readMeta(operationIDs("monitoring.message_details")...),
	"monitoring.session":                readMeta(operationIDs("monitoring.session_analysis")...),
	"sandbox.status":                    readMeta(operationIDs("sandbox.status")...),
	"sandbox.sessions":                  readMeta(operationIDs("sandbox.sessions")...),
	"sandbox.errors":                    readMeta(operationIDs("sandbox.errors")...),
	"sandbox.config.get":                readMeta(operationIDs("workspace.sandbox.get")...),
	"sandbox.config.reset":              writeMeta(operationIDs("workspace.sandbox.reset"), schemaWriteOptions{SupportsDryRun: true, RequiresYes: true, Destructive: true, Readbacks: []schemaOperation{readbackID("workspace.sandbox.get")}}),
	"sandbox.config.update":             writeMeta(operationIDs("workspace.sandbox.update"), schemaWriteOptions{SupportsDryRun: true, RequiresYes: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("workspace.sandbox.get")}}),
	"sandbox.config.check": func() schemaCommandMeta {
		meta := readMeta(operationIDs("workspace.sandbox.check")...)
		meta.RequiresSavedContext, meta.RequiresWorkspace = true, true
		return meta
	}(),
	"sandbox.config.test": writeMeta(operationIDs("workspace.sandbox.test"), schemaWriteOptions{SupportsDryRun: true, RequiresYes: true}),

	"schema":                {},
	"completion":            {},
	"completion.bash":       {},
	"completion.fish":       {},
	"completion.powershell": {},
	"completion.zsh":        {},
	"status":                readMeta(operationIDs("system.info", "system.context", "system.capabilities")...),
	"doctor":                readMeta(operationIDs("system.info", "system.context", "system.capabilities")...),
	"install": {
		Mutating: true, SupportsDryRun: true,
		FlagApplicability: map[string]schemaFlagApplicability{
			"context":       {Status: "rejected", Reason: i18n.Source("install does not use context")},
			"endpoint":      {Status: "rejected", Reason: i18n.Source("install generates its own local endpoint")},
			"api-key-stdin": {Status: "rejected", Reason: i18n.Source("install does not accept a Workspace API Key")},
		},
	},
	"adopt": {
		Mutating: true, RequiresConnection: true, RequiredFlags: map[string]bool{"endpoint": true, "file": true, "project": true},
		FlagApplicability: map[string]schemaFlagApplicability{
			"context": {Status: "rejected", Reason: i18n.Source("adopt uses an explicit endpoint")},
		},
	},
	"upgrade.backups": {FlagApplicability: map[string]schemaFlagApplicability{
		"endpoint":      {Status: "rejected", Reason: "Backup inventory reads local records"},
		"api-key-stdin": {Status: "rejected", Reason: "Backup inventory reads local records"},
	}, InputConflicts: []schemaConflict{{Operands: []schemaOperand{{Flag: "name", Present: true}, {Flag: "dir", Present: true}}, Reason: "--name and --dir are mutually exclusive"}}},
	"start":             {Mutating: true},
	"sysconfig.path":    {},
	"sysconfig.get":     {},
	"sysconfig.set":     {Mutating: true, RequiresYes: true, SupportsDryRun: true},
	"sysconfig.unset":   {Mutating: true, RequiresYes: true, SupportsDryRun: true},
	"sysconfig.edit":    {Mutating: true, RequiresYes: true, SupportsDryRun: true},
	"autostart.status":  {FlagApplicability: autostartFlags()},
	"autostart.enable":  {Mutating: true, FlagApplicability: autostartFlags()},
	"autostart.disable": {Mutating: true, FlagApplicability: autostartFlags()},
	"stop":              {Mutating: true},
	"restart":           {Mutating: true},
	"upgrade":           {Mutating: true, Destructive: true, RequiresYes: true, SupportsDryRun: true},
	"migrate": {Mutating: true, Destructive: true, RequiresYes: true, SupportsDryRun: true,
		RequiredFlags: map[string]bool{"from": true, "to": true},
		FlagApplicability: map[string]schemaFlagApplicability{
			"context": migrateLocalFlag, "endpoint": migrateLocalFlag, "api-key-stdin": migrateLocalFlag, "as-member": migrateLocalFlag,
		}},
	"update":    {Mutating: true},
	"uninstall": {Mutating: true, Destructive: true, RequiresYes: true},
	"logs": {ConditionalOutputs: []schemaConditionalOutput{
		{When: flagEquals("follow", true), Format: "default", Encoding: "text-lines"},
		{When: flagEquals("follow", true), Format: "json", Encoding: "json-lines"},
	}, InputConflicts: []schemaConflict{{
		Operands: []schemaOperand{{Flag: "follow", Equals: true}, {Flag: "output", Equals: "yaml"}},
		Reason:   i18n.Source("logs --follow does not support YAML output"),
	}}},
	"version": {Operations: []schemaOperation{conditionalOperation("system.info", flagEquals("server", true))}, FlagApplicability: serverOnlyConnectionFlags()},
	"raw": func() schemaCommandMeta {
		meta := readMeta(operationIDs("system.info")...)
		meta.ArgumentMin, meta.ArgumentMax, meta.ArgumentAllowed = intPointer(0), intPointer(2), []int{0, 2}
		meta.FlagApplicability = map[string]schemaFlagApplicability{"file": {Status: "rejected", Reason: i18n.Source("raw does not accept a request body")}}
		return meta
	}(),
	"api.get":      {Operations: []schemaOperation{{Template: "registered operation for GET {path}", Values: []string{"path"}}}, RequiresConnection: true},
	"api.post":     {Operations: []schemaOperation{{Template: "registered operation for POST {path}", Values: []string{"path"}}}, RequiresConnection: true},
	"whoami":       readMeta(operationIDs("system.context")...),
	"capabilities": readMeta(operationIDs("system.context", "system.capabilities")...),

	"provider.list":        readMeta(operationIDs("provider.list")...),
	"provider.get":         readMeta(operationIDs("provider.get")...),
	"provider.create":      writeMeta(operationIDs("provider.create"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("provider.get")}}),
	"provider.update":      writeMeta(operationIDs("provider.update"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("provider.get")}}),
	"provider.delete":      writeMeta(operationIDs("provider.delete"), schemaWriteOptions{SupportsDryRun: true, Destructive: true, RequiresYes: true, Readbacks: []schemaOperation{readbackID("provider.get")}}),
	"provider.scan-models": writeMeta(operationIDs("provider.scan_models"), schemaWriteOptions{SupportsDryRun: true, Preconditions: []schemaOperation{preconditionID("provider.get")}}),

	"model.list":   modelMeta("list"),
	"model.chats":  readMeta(operationIDs("pipeline.metadata", "pipeline.list", preconditionID("operation.invoke"))...),
	"model.get":    modelMeta("get"),
	"model.create": modelMeta("create", "file"),
	"model.update": modelMeta("update", "file"),
	"model.delete": modelMeta("delete"),
	"model.test":   modelMeta("test"),

	"bot.list":   readMeta(operationIDs("bot.list")...),
	"bot.get":    readMeta(operationIDs("bot.get")...),
	"bot.create": writeMeta(operationIDs("bot.create"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("bot.get")}}),
	"bot.update": writeMeta(operationIDs("bot.update"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("bot.get")}}),
	"bot.delete": writeMeta(operationIDs("bot.delete"), schemaWriteOptions{SupportsDryRun: true, Destructive: true, RequiresYes: true, Readbacks: []schemaOperation{readbackID("bot.get")}}),

	"pipeline.list":   readMeta(operationIDs("pipeline.list")...),
	"pipeline.get":    readMeta(operationIDs("pipeline.get")...),
	"pipeline.apply":  writeMeta(operationIDs("pipeline.create", "pipeline.update"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("pipeline.get")}}),
	"pipeline.copy":   writeMeta(operationIDs("pipeline.copy"), schemaWriteOptions{SupportsDryRun: true, Readbacks: []schemaOperation{readbackID("pipeline.get")}}),
	"pipeline.delete": writeMeta(operationIDs("pipeline.delete"), schemaWriteOptions{SupportsDryRun: true, Destructive: true, RequiresYes: true, Readbacks: []schemaOperation{readbackID("pipeline.get")}}),

	"task.list": readMeta(operationIDs("task.list")...),
	"task.get": func() schemaCommandMeta {
		meta := readMeta(operationIDs("task.get")...)
		meta.SupportsWait = true
		return meta
	}(),

	"knowledge-base.list":        readMeta(operationIDs("knowledge_base.list")...),
	"knowledge-base.get":         readMeta(operationIDs("knowledge_base.get")...),
	"knowledge-base.create":      writeMeta(operationIDs("knowledge_base.create"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("knowledge_base.get")}}),
	"knowledge-base.update":      writeMeta(operationIDs("knowledge_base.update"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("knowledge_base.get")}}),
	"knowledge-base.delete":      writeMeta(operationIDs("knowledge_base.delete"), schemaWriteOptions{SupportsDryRun: true, Destructive: true, RequiresYes: true, Readbacks: []schemaOperation{readbackID("knowledge_base.get")}}),
	"knowledge-base.retrieve":    readMetaWithFlags(operationIDs("knowledge_base.retrieve"), "file"),
	"knowledge-base.evaluate":    readMetaWithFlags(operationIDs("knowledge_base.retrieve"), "cases"),
	"knowledge-base.file.get":    readMeta(operationIDs("knowledge_base.file.list")...),
	"knowledge-base.file.list":   readMeta(operationIDs("knowledge_base.file.list")...),
	"knowledge-base.file.delete": writeMeta(operationIDs("knowledge_base.file.delete"), schemaWriteOptions{SupportsDryRun: true, Destructive: true, RequiresYes: true, Readbacks: []schemaOperation{readbackID("knowledge_base.file.list")}}),
	"knowledge-base.ingest": func() schemaCommandMeta {
		local := &schemaCondition{Flag: "artifact", Absent: true}
		meta := writeMeta(operationIDs(conditionalID("knowledge_base.file.store", local), conditionalID("file.document.upload", local), conditionalID("knowledge.file.store_artifact", &schemaCondition{Flag: "artifact", NotEquals: ""}), "knowledge_base.get", conditionalID("task.get", flagEquals("wait", true)), conditionalID("knowledge_base.file.list", &schemaCondition{Flag: "journal", NotEquals: ""})), schemaWriteOptions{SupportsDryRun: true, SupportsWait: true})
		meta.RequiredOneOf = [][]string{{"file", "dir", "artifact"}}
		for _, flag := range ingestLocalFlags {
			meta.InputConflicts = append(meta.InputConflicts, schemaConflict{
				Operands: []schemaOperand{{Flag: "artifact", Present: true}, {Flag: flag, Present: true}}, Reason: i18n.Source(ingestArtifactConflict),
			})
		}
		meta.FlagApplicability = map[string]schemaFlagApplicability{"resume": {
			Status: "conditional", When: &schemaCondition{Flag: "journal", NotEquals: ""}, Reason: i18n.Source("Resume requires the same journal and input group"),
		}}
		return meta
	}(),

	"plugin.list":          readMeta(operationIDs("plugin.list")...),
	"plugin.get":           readMeta(operationIDs("plugin.get")...),
	"plugin.config.get":    readMeta(operationIDs("plugin.config.get")...),
	"plugin.config.update": writeMeta(operationIDs("plugin.config.update"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("plugin.config.get")}}),
	"plugin.logs":          readMeta(operationIDs("plugin.logs")...),
	"plugin.delete":        writeMeta(operationIDs("plugin.delete", readbackID("plugin.get"), conditionalID("task.get", flagEquals("wait", true))), schemaWriteOptions{SupportsDryRun: true, SupportsWait: true, Destructive: true, RequiresYes: true}),
	"plugin.install.github": func() schemaCommandMeta {
		meta := writeMeta(operationIDs("plugin.install.github", conditionalID("task.get", flagEquals("wait", true))), schemaWriteOptions{SupportsDryRun: true, SupportsWait: true})
		meta.RequiredOneOf = [][]string{{"file", "branch"}}
		meta.InputConflicts = []schemaConflict{{Operands: []schemaOperand{{Flag: "file", Present: true}, {Flag: "branch", Present: true}}, Reason: i18n.Source("Provide OWNER/REPO with --branch (optionally --subdir), or use --file alone")}}
		meta.FlagApplicability = map[string]schemaFlagApplicability{"subdir": {
			Status: "conditional", When: &schemaCondition{Flag: "branch", NotEquals: ""}, Reason: i18n.Source("Plugin directory within the branch (defaults to the repository root)"),
		}}
		return meta
	}(),
	"plugin.install.marketplace": writeMeta(operationIDs("plugin.install.marketplace", conditionalID("task.get", flagEquals("wait", true))), schemaWriteOptions{SupportsDryRun: true, SupportsWait: true, RequiredFlags: []string{"file"}}),
	"plugin.install.local":       writeMeta(operationIDs("plugin.install.local", conditionalID("task.get", flagEquals("wait", true))), schemaWriteOptions{SupportsDryRun: true, SupportsWait: true, RequiredFlags: []string{"file"}}),
	"plugin.upgrade":             writeMeta(operationIDs("plugin.upgrade", conditionalID("task.get", flagEquals("wait", true)), conditionalID("task.get", flagEquals("confirm-permissions", true)), conditionalID("plugin.permissions.update", flagEquals("confirm-permissions", true))), schemaWriteOptions{SupportsDryRun: true, SupportsWait: true, Preconditions: []schemaOperation{preconditionID("plugin.get")}, Readbacks: []schemaOperation{readbackID("plugin.get"), readbackID("plugin.permissions.get")}}),
	"plugin.restore":             writeMeta(operationIDs("plugin.restore", conditionalID("task.get", flagEquals("wait", true))), schemaWriteOptions{SupportsDryRun: true, SupportsWait: true, RequiresYes: true, Preconditions: []schemaOperation{preconditionID("plugin.get")}, Readbacks: []schemaOperation{readbackID("plugin.get")}}),

	"skill.list":           readMeta(operationIDs("skill.list")...),
	"skill.get":            readMeta(operationIDs("skill.get")...),
	"skill.revisions":      readMeta(operationIDs("skill.revision.list", preconditionID("operation.invoke"))...),
	"skill.create":         writeMeta(operationIDs("skill.create"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("skill.get")}}),
	"skill.update":         writeMeta(operationIDs("skill.update"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("skill.get")}}),
	"skill.delete":         writeMeta(operationIDs("skill.delete"), schemaWriteOptions{SupportsDryRun: true, Destructive: true, RequiresYes: true, Readbacks: []schemaOperation{readbackID("skill.get")}}),
	"skill.file.list":      readMeta(operationIDs("skill.files.list")...),
	"skill.file.read":      readMeta(operationIDs("skill.files.read")...),
	"skill.file.write":     writeMeta(operationIDs("skill.files.write"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("skill.files.read")}}),
	"skill.preview":        readMeta(operationIDs("skill.preview")...),
	"skill.push":           writeMeta(operationIDs(conditionalID("skill.package.preview", flagEquals("dry-run", true)), conditionalID("skill.package.publish", flagEquals("dry-run", false)), conditionalID("skill.get", flagEquals("dry-run", false))), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"dir", "base-revision"}}),
	"skill.install.github": writeMeta(operationIDs("skill.install.github"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}}),
	"skill.restore": writeMeta(operationIDs(
		"skill.revision.preview", conditionalID("skill.revision.restore", flagEquals("dry-run", false)),
		schemaOperation{ID: "skill.package.get", Role: "fallback"}, schemaOperation{ID: "skill.package.preview", Role: "fallback"},
		schemaOperation{ID: "skill.package.publish", Role: "fallback", When: flagEquals("dry-run", false)},
		conditionalID("skill.get", flagEquals("dry-run", false)),
	), schemaWriteOptions{SupportsDryRun: true, RequiresYes: true, Destructive: true, RequiredFlags: []string{"revision", "base-revision"}}),
	"skill.install.upload": func() schemaCommandMeta {
		meta := writeMeta(operationIDs("skill.install.upload"), schemaWriteOptions{SupportsDryRun: true})
		meta.RequiredOneOf = [][]string{{"file", "dir"}}
		meta.InputConflicts = []schemaConflict{{Operands: []schemaOperand{{Flag: "file", Present: true}, {Flag: "dir", Present: true}}, Reason: i18n.Source("Provide exactly one --file or --dir")}}
		return meta
	}(),

	"mcp-server.list":               readMeta(operationIDs("mcp_server.list")...),
	"mcp-server.get":                readMeta(operationIDs("mcp_server.get")...),
	"mcp-server.create":             writeMeta(operationIDs("mcp_server.create"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("mcp_server.get")}}),
	"mcp-server.update":             writeMeta(operationIDs("mcp_server.update"), schemaWriteOptions{SupportsDryRun: true, RequiredFlags: []string{"file"}, Readbacks: []schemaOperation{readbackID("mcp_server.get")}}),
	"mcp-server.delete":             writeMeta(operationIDs("mcp_server.delete"), schemaWriteOptions{SupportsDryRun: true, Destructive: true, RequiresYes: true, Readbacks: []schemaOperation{readbackID("mcp_server.get")}}),
	"mcp-server.resources":          readMeta(operationIDs("mcp_server.resources")...),
	"mcp-server.resource-templates": readMeta(operationIDs("mcp_server.resource_templates")...),
	"mcp-server.resource-read":      readMetaWithFlags(operationIDs("mcp_server.resource_read"), "file"),
	"mcp-server.logs":               readMeta(operationIDs("mcp_server.logs")...),
	"mcp-server.test":               writeMeta(operationIDs("mcp_server.test", conditionalArgumentID("mcp_server.get", "server-name", "_"), conditionalID("task.get", flagEquals("wait", true))), schemaWriteOptions{SupportsDryRun: true, SupportsWait: true}),

	"context.add": {Mutating: true, RequiredFlags: map[string]bool{"endpoint": true}, FlagApplicability: localContextMutationFlags()},
	"context.update": {Mutating: true, FlagApplicability: localContextMutationFlags(), InputConflicts: []schemaConflict{
		{Operands: []schemaOperand{{Flag: "api-key-env", Present: true}, {Flag: "clear-credential", Equals: true}}, Reason: i18n.Source("Cannot combine api-key-env and clear-credential")},
		{Operands: []schemaOperand{{Flag: "expect-workspace", Present: true}, {Flag: "clear-binding", Equals: true}}, Reason: i18n.Source("Cannot combine expect-workspace and clear-binding")},
	}},
	"context.list":   {FlagApplicability: localContextFlags()},
	"context.show":   {},
	"context.use":    {Mutating: true, FlagApplicability: localContextFlags()},
	"context.remove": {Mutating: true, Destructive: true, RequiresYes: true, FlagApplicability: localContextFlags()},
	"context.check":  {Operations: operationIDs("system.info", "system.context"), RequiresConnection: true, InputConflicts: contextCheckConflicts()},
}

func contextCheckConflicts() []schemaConflict {
	conflicts := make([]schemaConflict, 0, 4)
	for _, operand := range []schemaOperand{
		{Flag: "context", Present: true},
		{Flag: "endpoint", Present: true},
		{Flag: "api-key-stdin", Equals: true},
		{Argument: "name", Present: true},
	} {
		conflicts = append(conflicts, schemaConflict{Operands: []schemaOperand{{Flag: "all", Equals: true}, operand}, Reason: i18n.T("--all cannot be combined with target overrides")})
	}
	return conflicts
}

func localContextFlags() map[string]schemaFlagApplicability {
	flags := map[string]schemaFlagApplicability{}
	for _, name := range []string{"api-key-stdin", "context", "endpoint", "timeout"} {
		flags[name] = schemaFlagApplicability{Status: "rejected", Reason: i18n.T("Local context commands do not accept connection overrides")}
	}
	return flags
}

func autostartFlags() map[string]schemaFlagApplicability {
	flags := map[string]schemaFlagApplicability{}
	for _, name := range []string{"api-key-stdin", "context", "endpoint"} {
		flags[name] = schemaFlagApplicability{Status: "rejected", Reason: i18n.T("autostart uses a local instance name or directory")}
	}
	return flags
}

func localContextMutationFlags() map[string]schemaFlagApplicability {
	return map[string]schemaFlagApplicability{
		"api-key-stdin": {Status: "rejected", Reason: i18n.T("Local context commands do not accept connection overrides")},
		"context":       {Status: "rejected", Reason: i18n.T("Local context commands do not accept connection overrides")},
	}
}

func serverOnlyConnectionFlags() map[string]schemaFlagApplicability {
	flags := map[string]schemaFlagApplicability{}
	for _, name := range []string{"api-key-stdin", "context", "endpoint", "timeout"} {
		flags[name] = schemaFlagApplicability{Status: "conditional", When: flagEquals("server", true), Reason: i18n.T("Only applies with --server")}
	}
	return flags
}

type schemaWriteOptions struct {
	SupportsDryRun bool
	SupportsWait   bool
	Destructive    bool
	RequiresYes    bool
	RequiredFlags  []string
	Preconditions  []schemaOperation
	Readbacks      []schemaOperation
}

func operationIDs(values ...any) []schemaOperation {
	operations := make([]schemaOperation, 0, len(values))
	for _, value := range values {
		switch typed := value.(type) {
		case string:
			operations = append(operations, schemaOperation{ID: typed})
		case schemaOperation:
			operations = append(operations, typed)
		}
	}
	return operations
}

func conditionalID(id string, condition *schemaCondition) schemaOperation {
	return schemaOperation{ID: id, When: condition}
}

func conditionalOperation(id string, condition *schemaCondition) schemaOperation {
	return conditionalID(id, condition)
}

func flagEquals(name string, value any) *schemaCondition {
	return &schemaCondition{Flag: name, Equals: value}
}

func conditionalArgumentID(id, argument string, notEquals any) schemaOperation {
	return schemaOperation{ID: id, When: &schemaCondition{Argument: argument, Present: true, NotEquals: notEquals}}
}

func readbackID(id string) schemaOperation {
	return schemaOperation{ID: id, Role: "readback"}
}

func preconditionID(id string) schemaOperation {
	return schemaOperation{ID: id, Role: "precondition"}
}

func readbackTemplate(template string, values []string) schemaOperation {
	return schemaOperation{Template: template, Values: values, Role: "readback"}
}

func readMeta(operations ...schemaOperation) schemaCommandMeta {
	return schemaCommandMeta{Operations: operations, RequiresConnection: true}
}

func readMetaWithFlags(operations []schemaOperation, required ...string) schemaCommandMeta {
	meta := readMeta(operations...)
	meta.RequiredFlags = requiredFlagSet(required...)
	return meta
}

func writeMeta(operations []schemaOperation, options schemaWriteOptions) schemaCommandMeta {
	allOperations := append([]schemaOperation{}, options.Preconditions...)
	allOperations = append(allOperations, operations...)
	allOperations = append(allOperations, options.Readbacks...)
	return schemaCommandMeta{
		Operations: allOperations, Mutating: true, Destructive: options.Destructive, RequiresYes: options.RequiresYes,
		RequiresConnection: true, RequiresSavedContext: true, RequiresWorkspace: true,
		SupportsDryRun: options.SupportsDryRun, SupportsWait: options.SupportsWait,
		RequiredFlags: requiredFlagSet(options.RequiredFlags...),
	}
}

func requiredFlagSet(names ...string) map[string]bool {
	flags := make(map[string]bool, len(names))
	for _, name := range names {
		flags[name] = true
	}
	return flags
}

func modelMeta(operation string, requiredFlags ...string) schemaCommandMeta {
	meta := writeMeta(nil, schemaWriteOptions{RequiredFlags: requiredFlags})
	modelTypes := []string{"llm", "embedding", "rerank", "asr", "tts"}
	meta.Operations = []schemaOperation{{Template: "model.{type}." + operation, Values: modelTypes, When: &schemaCondition{Flag: "type", OneOf: modelTypes}}}
	if operation == "create" || operation == "update" || operation == "delete" {
		meta.Operations = append(meta.Operations, schemaOperation{Template: "model.{type}.get", Values: modelTypes, Role: "readback"})
	}
	if operation == "test" {
		meta.Operations = append(meta.Operations, schemaOperation{
			Template: "model.{type}.get", Values: modelTypes, Role: "precondition",
			When: &schemaCondition{Argument: "uuid", Present: true, NotEquals: "_"},
		})
	}
	if operation == "list" {
		meta.Operations = append(meta.Operations, schemaOperation{Template: "model.{type}.list", Values: []string{"llm", "embedding", "rerank"}, When: &schemaCondition{Flag: "type", Absent: true}})
	} else {
		meta.RequiredFlags["type"] = true
	}
	if operation == "list" || operation == "get" {
		meta.Mutating = false
		meta.RequiresSavedContext = false
		meta.RequiresWorkspace = false
	}
	if operation == "test" {
		meta.Mutating = true
		meta.SupportsDryRun = true
	}
	if operation == "create" || operation == "update" {
		meta.SupportsDryRun = true
	}
	if operation == "delete" {
		meta.Destructive, meta.RequiresYes, meta.SupportsDryRun = true, true, true
	}
	return meta
}

func intPointer(value int) *int { return &value }

func newSchemaCommand(deps Dependencies, flags *globalFlags) *cobra.Command {
	var commandName string
	var summary bool
	cmd := &cobra.Command{
		Use:   "schema",
		Short: i18n.T("Output machine-readable command schema"),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := buildSchema(cmd.Root(), deps.Version, commandName)
			if err != nil {
				return emitCommand(deps, flags, app.Result{}, err)
			}
			if summary {
				index := []map[string]any{}
				for _, item := range data.Commands {
					index = append(index, map[string]any{"name": item.Name, "summary": item.Summary, "executable": item.Executable, "mutating": item.Mutating})
				}
				return emitCommand(deps, flags, app.Result{Data: map[string]any{"schema_version": data.SchemaVersion, "cli_version": data.CLIVersion, "commands": index}}, nil)
			}
			return emitCommand(deps, flags, app.Result{Data: data}, nil)
		},
	}
	cmd.Flags().StringVar(&commandName, "command", "", i18n.T("Filter command or group, e.g. bot, bot.update or 'bot update'"))
	cmd.Flags().BoolVar(&summary, "summary", false, i18n.T("Output the command index only; read individual details on demand"))
	return cmd
}

func buildSchema(root *cobra.Command, cliVersion, filter string) (schemaDocument, error) {
	if err := validateSchemaMetadata(root); err != nil {
		return schemaDocument{}, err
	}
	filter = strings.Join(strings.Fields(strings.TrimSpace(filter)), ".")
	commands := make([]schemaCommand, 0)
	collectSchemaCommands(root, nil, &commands)
	if filter != "" {
		found := false
		filtered := commands[:0]
		for _, command := range commands {
			if command.Name == filter || strings.HasPrefix(command.Name, filter+".") {
				found = true
				filtered = append(filtered, command)
			}
		}
		if !found {
			return schemaDocument{}, result.New("input", i18n.T("Unknown command schema: ")+filter)
		}
		commands = filtered
	}
	return schemaDocument{
		SchemaVersion: commandSchemaVersion,
		CLIVersion:    cliVersion,
		Commands:      commands,
		ExitCodes: map[string]int{
			"success": 0, "input": 2, "auth": 3, "permission": 4, "not_found": 5,
			"precondition": 6, "network": 7, "result_unknown": 7, "incompatible": 8, "recovery_required": 9, "server": 10, "internal": 10,
		},
		ExitCodeDescriptions: map[string]string{
			"success":           i18n.T("Command succeeded"),
			"input":             i18n.T("Invalid input or configuration"),
			"auth":              i18n.T("Credential is invalid, expired or revoked"),
			"permission":        i18n.T("Current credential has insufficient permissions"),
			"not_found":         i18n.T("Target resource does not exist"),
			"precondition":      i18n.T("Safety prerequisites or resource state not satisfied"),
			"network":           i18n.T("Network, TLS, timeout or cancellation"),
			"incompatible":      i18n.T("Incompatible endpoint, protocol or server capability"),
			"internal":          i18n.T("CLI schema or unclassified internal error"),
			"server":            i18n.T("Server or unclassified service error"),
			"result_unknown":    i18n.T("Request may have been submitted but its result is unconfirmed"),
			"recovery_required": i18n.T("Local upgrade incomplete; inspect and recover deployment state"),
		},
	}, nil
}

func collectSchemaCommands(parent *cobra.Command, prefix []string, result *[]schemaCommand) {
	children := append([]*cobra.Command(nil), parent.Commands()...)
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	for _, child := range children {
		if child.Hidden || child.Name() == "help" {
			continue
		}
		path := append(append([]string(nil), prefix...), child.Name())
		name := strings.Join(path, ".")
		meta := schemaMetaByName[name]
		*result = append(*result, schemaCommand{
			Examples:              child.Example,
			Name:                  name,
			Path:                  path,
			Summary:               child.Short,
			Executable:            len(child.Commands()) == 0 || child.Runnable(),
			Aliases:               append([]string(nil), child.Aliases...),
			Arguments:             schemaArgumentsFor(child, meta),
			Flags:                 schemaFlagsFor(child, meta),
			Operations:            append([]schemaOperation{}, meta.Operations...),
			Mutating:              meta.Mutating,
			Destructive:           meta.Destructive,
			RequiresYes:           meta.RequiresYes,
			RequiresConnection:    meta.RequiresConnection,
			RequiresSavedContext:  meta.RequiresSavedContext,
			RequiresWorkspaceBind: meta.RequiresWorkspace,
			SupportsDryRun:        meta.SupportsDryRun,
			SupportsWait:          meta.SupportsWait,
			InputConflicts:        schemaInputConflicts(meta, schemaFlagsFor(child, meta)),
			RequiredOneOf:         meta.RequiredOneOf,
			DefaultOutput:         defaultOutputFor(child),
			MachineOutputs:        machineOutputsFor(child),
			OutputEnvelope:        outputEnvelopeFor(child),
			ConditionalOutputs:    meta.ConditionalOutputs,
		})
		collectSchemaCommands(child, path, result)
	}
}

func defaultOutputFor(command *cobra.Command) string {
	if !command.Runnable() {
		return "help"
	}
	if strings.HasPrefix(commandPath(command), "completion.") {
		return "shell"
	}
	if commandPath(command) == "schema" || strings.HasPrefix(commandPath(command), "run.") {
		return "json"
	}
	return "default"
}

func machineOutputsFor(command *cobra.Command) []string {
	if defaultOutputFor(command) == "help" || defaultOutputFor(command) == "shell" {
		return []string{}
	}
	return []string{"json", "yaml"}
}

func outputEnvelopeFor(command *cobra.Command) string {
	if len(machineOutputsFor(command)) == 0 {
		return ""
	}
	return "result-envelope"
}

func validateSchemaMetadata(root *cobra.Command) error {
	var validate func(*cobra.Command, []string) error
	validate = func(parent *cobra.Command, prefix []string) error {
		for _, child := range parent.Commands() {
			if child.Hidden || child.Name() == "help" {
				continue
			}
			path := append(append([]string(nil), prefix...), child.Name())
			name := strings.Join(path, ".")
			meta, registered := schemaMetaByName[name]
			if len(child.Commands()) == 0 {
				if !registered {
					return result.New("internal", i18n.T("Command lacks schema metadata: ")+name)
				}
				flags := schemaFlagsFor(child, meta)
				for flagName := range meta.RequiredFlags {
					if !schemaHasFlag(flags, flagName) {
						return result.New("internal", i18n.T("schema metadata references a nonexistent flag: ")+name+" --"+flagName)
					}
				}
				for _, group := range meta.RequiredOneOf {
					if len(group) == 0 {
						return result.New("internal", i18n.T("schema at-least-one group must not be empty: ")+name)
					}
					for _, flagName := range group {
						if !schemaHasFlag(flags, flagName) {
							return result.New("internal", i18n.T("schema required group references a nonexistent flag: ")+name+" --"+flagName)
						}
					}
				}
				for flagName, applicability := range meta.FlagApplicability {
					if !schemaHasFlag(flags, flagName) {
						return result.New("internal", i18n.T("schema metadata references a nonexistent flag: ")+name+" --"+flagName)
					}
					if applicability.Status != "available" && applicability.Status != "conditional" && applicability.Status != "rejected" {
						return result.New("internal", i18n.T("Invalid schema flag applicability: ")+name+" --"+flagName)
					}
				}
				if meta.SupportsDryRun && !schemaHasFlag(flags, "dry-run") {
					return result.New("internal", i18n.T("schema metadata declares a nonexistent --dry-run: ")+name)
				}
				if meta.SupportsWait && !schemaHasFlag(flags, "wait") {
					return result.New("internal", i18n.T("schema metadata declares a nonexistent --wait: ")+name)
				}
				if meta.RequiresYes && !schemaHasFlag(flags, "yes") {
					return result.New("internal", i18n.T("schema metadata declares a nonexistent --yes: ")+name)
				}
				if meta.Destructive && !meta.RequiresYes {
					return result.New("internal", i18n.T("Destructive commands must require --yes: ")+name)
				}
			}
			if err := validate(child, path); err != nil {
				return err
			}
		}
		return nil
	}
	return validate(root, nil)
}

func schemaHasFlag(flags []schemaFlag, name string) bool {
	for _, flag := range flags {
		if flag.Name == name {
			return true
		}
	}
	return false
}

func schemaArgumentsFor(command *cobra.Command, meta schemaCommandMeta) schemaArguments {
	arguments := parseArguments(command.Use)
	if commandPath(command) == "task.get" && len(arguments) > 0 {
		arguments[0].Pattern = "^[0-9]+$"
	}
	min, max := len(arguments), len(arguments)
	for _, argument := range arguments {
		if !argument.Required {
			min--
		}
	}
	if meta.ArgumentMin != nil {
		min = *meta.ArgumentMin
	}
	if meta.ArgumentMax != nil {
		max = *meta.ArgumentMax
	}
	return schemaArguments{Min: min, Max: max, AllowedCount: append([]int(nil), meta.ArgumentAllowed...), Items: arguments}
}

func parseArguments(use string) []schemaArgument {
	matches := placeholderPattern.FindAllString(use, -1)
	arguments := make([]schemaArgument, 0)
	for _, match := range matches {
		required := strings.HasPrefix(match, "<")
		inner := strings.TrimSpace(match[1 : len(match)-1])
		for _, name := range strings.Fields(inner) {
			arguments = append(arguments, schemaArgument{Name: name, Type: "string", Required: required})
		}
	}
	return arguments
}

func schemaFlagsFor(command *cobra.Command, meta schemaCommandMeta) []schemaFlag {
	flags := make([]schemaFlag, 0)
	seen := make(map[string]bool)
	appendFlags := func(set *pflag.FlagSet, scope string) {
		set.VisitAll(func(flag *pflag.Flag) {
			if scope == "inherited" && !runtimeFlagAllowed(commandPath(command), flag.Name) {
				return
			}
			if flag.Hidden || seen[flag.Name] {
				return
			}
			seen[flag.Name] = true
			schemaFlagValue := schemaFlag{
				Name: flag.Name, Shorthand: flag.Shorthand, Type: flag.Value.Type(),
				Default: parseDefault(flag), Required: meta.RequiredFlags[flag.Name], Scope: scope, Usage: flag.Usage,
			}
			schemaFlagValue.Enum = flagEnum(commandPath(command), flag.Name)
			if flag.Name == "output" {
				schemaFlagValue.Default = nil
				schemaFlagValue.Enum = []string{"json", "yaml", "yml"}
			}
			if applicability, ok := meta.FlagApplicability[flag.Name]; ok {
				value := applicability
				schemaFlagValue.Applicability = &value
			}
			flags = append(flags, schemaFlagValue)
		})
	}
	appendFlags(command.LocalNonPersistentFlags(), "local")
	appendFlags(command.InheritedFlags(), "inherited")
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	return flags
}

func schemaInputConflicts(meta schemaCommandMeta, flags []schemaFlag) []schemaConflict {
	conflicts := append([]schemaConflict(nil), meta.InputConflicts...)
	hasAPIKeyStdin := false
	hasStdinFile := false
	hasDryRun := false
	hasWait := false
	for _, flag := range flags {
		if flag.Name == "api-key-stdin" {
			hasAPIKeyStdin = true
		}
		if flag.Name == "file" && flag.Type == "string" && strings.Contains(flag.Usage, "stdin") {
			hasStdinFile = true
		}
		if flag.Name == "dry-run" {
			hasDryRun = true
		}
		if flag.Name == "wait" {
			hasWait = true
		}
	}
	if hasAPIKeyStdin && hasStdinFile {
		conflicts = append(conflicts, schemaConflict{
			Operands: []schemaOperand{{Flag: "api-key-stdin", Equals: true}, {Flag: "file", Equals: "-"}},
			Reason:   i18n.T("API Key and request body cannot both read stdin"),
		})
	}
	if meta.SupportsDryRun && meta.SupportsWait && hasDryRun && hasWait {
		conflicts = append(conflicts, schemaConflict{
			Operands: []schemaOperand{{Flag: "dry-run", Equals: true}, {Flag: "wait", Equals: true}},
			Reason:   i18n.T("dry-run cannot be combined with wait"),
		})
	}
	return conflicts
}

func parseDefault(flag *pflag.Flag) any {
	value := flag.DefValue
	switch flag.Value.Type() {
	case "bool":
		if parsed, err := strconv.ParseBool(value); err == nil {
			return parsed
		}
	case "int", "int8", "int16", "int32", "int64":
		if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
			return parsed
		}
	case "float32", "float64":
		if parsed, err := strconv.ParseFloat(value, 64); err == nil {
			return parsed
		}
	case "stringSlice", "stringArray":
		if value == "[]" || value == "" {
			return []string{}
		}
		if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
			value = value[1 : len(value)-1]
		}
		if parsed, err := csv.NewReader(strings.NewReader(value)).Read(); err == nil {
			return parsed
		}
	}
	return value
}
