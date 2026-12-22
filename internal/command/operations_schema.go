package command

import (
	"strings"

	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/i18n"
)

func init() {
	schemaMetaByName["artifact.collect"] = readMetaWithFlags(operationIDs(preconditionID("operation.invoke"), "artifact.get", "artifact.read"), "manifest", "dir")
	schemaMetaByName["auth.show-key"] = schemaCommandMeta{RequiresYes: true, ConditionalOutputs: []schemaConditionalOutput{{When: flagEquals("yes", true), Format: "default", Encoding: "text-lines"}}}
	schemaMetaByName["auth.login"] = schemaCommandMeta{Mutating: true, RequiresConnection: true, RequiresSavedContext: true, RequiredFlags: requiredFlagSet("email")}
	schemaMetaByName["auth.set-token"] = schemaCommandMeta{Mutating: true, RequiresSavedContext: true, RequiredFlags: requiredFlagSet("stdin")}
	schemaMetaByName["auth.logout"] = schemaCommandMeta{Mutating: true, RequiresSavedContext: true}
	workspaceList := readMeta()
	workspaceList.FlagApplicability = map[string]schemaFlagApplicability{
		"api-key-stdin": {Status: "rejected", Reason: i18n.Source("workspace list uses the member session and cannot use --api-key-stdin")},
	}
	schemaMetaByName["workspace.list"] = workspaceList
	schemaMetaByName["file.image.get"] = readMeta(operationIDs("file.image.get")...)
	for path, identifier := range uploadOperations {
		schemaMetaByName[strings.ReplaceAll(path, " ", ".")] = writeMeta(operationIDs(identifier), schemaWriteOptions{RequiresYes: identifier != "skill.zip.preview", RequiredFlags: []string{"file"}})
	}
	schemaMetaByName["knowledge-base.migration.preview"] = readMeta(operationIDs("knowledge.migration.preview")...)
	schemaMetaByName["agent.runs.watch"] = readMeta(operationIDs("agent.runs.events", preconditionID("operation.invoke"))...)
	watch := readMetaWithFlags(operationIDs("monitoring.executions", "monitoring.execution.detail", preconditionID("operation.invoke")), "bot")
	watch.InputConflicts = []schemaConflict{{Operands: []schemaOperand{{Flag: "since", Present: true}, {Flag: "start-time", Present: true}}, Reason: i18n.Source("since and start-time are mutually exclusive")}}
	schemaMetaByName["monitoring.watch"] = watch
	bind := writeMeta(operationIDs("bot.routes.bind"), schemaWriteOptions{RequiresYes: true, SupportsDryRun: true, Preconditions: []schemaOperation{preconditionID("bot.get")}, Readbacks: []schemaOperation{readbackID("bot.get")}})
	bind.RequiredOneOf = [][]string{{"agent", "pipeline", "workflow"}}
	schemaMetaByName["bot.routes.bind"] = bind
	schemaMetaByName["provider.codex.login"] = writeMeta(operationIDs("provider.codex.start", "provider.codex.poll", "provider.codex.cancel"), schemaWriteOptions{RequiresYes: true, Readbacks: []schemaOperation{readbackID("provider.codex.status")}})
	chat := writeMeta(operationIDs(
		conditionalID("assistant.create", &schemaCondition{Argument: "conversation_id", Absent: true}),
		conditionalID("assistant.stream", &schemaCondition{Flag: "choose", Absent: true}),
		schemaOperation{Template: "POST /api/v1/assistant/conversations/{conversation_id}/turn", When: &schemaCondition{Flag: "choose"}},
	), schemaWriteOptions{RequiresYes: true, Preconditions: []schemaOperation{preconditionID("assistant.get")}})
	for _, other := range []string{"message", "approve", "reject"} {
		chat.InputConflicts = append(chat.InputConflicts, schemaConflict{Operands: []schemaOperand{{Flag: "choose", Present: true}, {Flag: other, Present: true}}, Reason: i18n.T("Submit setup choices separately")})
	}
	schemaMetaByName["assistant.chat"] = chat
	for _, name := range []string{"agent.runs.watch", "monitoring.watch", "provider.codex.login"} {
		meta := schemaMetaByName[name]
		meta.ConditionalOutputs = []schemaConditionalOutput{
			{When: flagEquals("output", "json"), Format: "json", Encoding: "json-stream"},
			{When: &schemaCondition{Flag: "output", OneOf: []string{"yaml", "yml"}}, Format: "yaml", Encoding: "yaml-documents"},
		}
		schemaMetaByName[name] = meta
	}
	schemaMetaByName["knowledge-base.migration.execute"] = writeMeta(operationIDs("knowledge.migration.execute"), schemaWriteOptions{RequiresYes: true})
	for _, spec := range operationCommands() {
		name := strings.ReplaceAll(spec.path, " ", ".")
		meta := readMeta(operationIDs(spec.id)...)
		details := friendlyOperationDetails[spec.id]
		meta.Operations = append(meta.Operations, preconditionID("operation.invoke"))
		if spec.id == "skill.directory.import" {
			meta.RequiredFlags = requiredFlagSet("file")
		}
		meta.InputConflicts = []schemaConflict{{Operands: []schemaOperand{{Flag: "file", Equals: "-"}, {Flag: "api-key-stdin", Equals: true}}, Reason: i18n.T("stdin can only have one reader")}}
		var outputFlag, conflict string
		switch spec.id {
		case "api_key.create":
			outputFlag, conflict = "key-stdout", i18n.Source("--key-stdout requires --yes and cannot be combined with --output")
		case "workspace.invitation.create":
			outputFlag, conflict = "link-stdout", i18n.Source("--link-stdout requires --yes and cannot be combined with --output")
		}
		if outputFlag != "" {
			meta.ConditionalOutputs = []schemaConditionalOutput{{When: flagEquals(outputFlag, true), Format: "default", Encoding: "text-lines"}}
			meta.InputConflicts = append(meta.InputConflicts, schemaConflict{
				Operands: []schemaOperand{{Flag: outputFlag, Equals: true}, {Flag: "output", Present: true}},
				Reason:   conflict,
			})
		}
		if spec.id == "agent.debug.stream" {
			meta.Operations = append(meta.Operations, conditionalID("artifact.create", &schemaCondition{Flag: "attach", NotEquals: []string{}}))
			meta.RequiredOneOf = [][]string{{"message", "file"}}
			meta.InputConflicts = []schemaConflict{{Operands: []schemaOperand{{Flag: "message", Present: true}, {Flag: "file", Present: true}}, Reason: i18n.Source("Provide exactly one --message or --file")}}
		}
		if spec.stream {
			meta.Operations = append(meta.Operations, preconditionID("operation.stream"))
		}
		if app.OperationWrites(details.description()) {
			meta.Mutating, meta.RequiresYes, meta.RequiresSavedContext, meta.RequiresWorkspace = true, true, true, true
		}
		schemaMetaByName[name] = meta
	}
	for _, name := range []string{"op.list", "op.describe", "op.call", "op.stream"} {
		meta := readMeta(operationIDs("operation.invoke")...)
		if name == "op.stream" {
			meta.Operations = append(meta.Operations, preconditionID("operation.stream"))
			meta.RequiredFlags = map[string]bool{"file": true}
		}
		schemaMetaByName[name] = meta
	}
	schemaMetaByName["plugin.permissions.confirm"] = writeMeta(operationIDs("plugin.permissions.get", "plugin.permissions.update"), schemaWriteOptions{RequiresYes: true})
	meta := schemaMetaByName["plugin.install.marketplace"]
	meta.RequiredFlags = nil
	meta.ArgumentAllowed = []int{0, 2}
	schemaMetaByName["plugin.install.marketplace"] = meta
}
