package command

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/app"
)

func TestCompactSchemaAndExamplesStayOffline(t *testing.T) {
	full := executeSchemaForTest(t, "schema")
	compact := executeSchemaForTest(t, "schema", "--summary")
	if compact.code != 0 || len(compact.output) >= len(full.output)/5 {
		t.Fatal("summary should be a small offline index")
	}
	group := executeSchemaForTest(t, "schema", "--command", "bot")
	var envelope schemaEnvelope
	if json.Unmarshal([]byte(group.output), &envelope) != nil || len(envelope.Data.Commands) < 3 {
		t.Fatal("missing command group")
	}
	one := executeSchemaForTest(t, "schema", "--command", "bot update")
	if json.Unmarshal([]byte(one.output), &envelope) != nil || len(envelope.Data.Commands) != 1 || !strings.Contains(envelope.Data.Commands[0].Examples, "request.yaml") {
		t.Fatal("space-separated command or shared examples missing")
	}
}

func TestMigrateLocalTargetContract(t *testing.T) {
	got := executeSchemaForTest(t, "schema", "--command", "migrate")
	var envelope schemaEnvelope
	if err := json.Unmarshal([]byte(got.output), &envelope); err != nil || len(envelope.Data.Commands) != 1 {
		t.Fatalf("migration schema: %d %s", got.code, got.output)
	}
	flags := envelope.Data.Commands[0].Flags
	for _, name := range []string{"from", "to"} {
		if !hasFlag(flags, name, "local", true) {
			t.Errorf("schema does not require --%s", name)
		}
	}
	for _, selector := range [][]string{{"--context", "remote"}, {"--endpoint", "https://remote.invalid"}, {"--api-key-stdin"}, {"--as-member"}} {
		if !isRejected(flags, strings.TrimPrefix(selector[0], "--")) {
			t.Errorf("schema accepts %s", selector[0])
		}
		for _, action := range []string{"--yes", "--dry-run"} {
			var out bytes.Buffer
			dir := t.TempDir()
			args := append([]string{"migrate", "-o", "json", "--from", filepath.Join(dir, "source"), "--to", filepath.Join(dir, "target"), action}, selector...)
			code := Execute(t.Context(), args, Dependencies{In: &panicReader{}, Out: &out, Err: io.Discard, LookupEnv: environmentLookup, Transport: panicRoundTripper{}})
			if code != 2 || !strings.Contains(out.String(), `"failed_step": "migrate_preflight"`) || !strings.Contains(out.String(), "--from") {
				t.Fatalf("%s %s: exit %d, %s", action, selector[0], code, &out)
			}
		}
	}
}

func TestMigrateRejectsInvalidTimeoutBeforeReadingInstances(t *testing.T) {
	for _, timeout := range []string{"", "oops", "0s", "-1s"} {
		var out bytes.Buffer
		args := []string{"migrate", "-o", "json", "--from", filepath.Join(t.TempDir(), "missing"), "--to", "unused", "--dry-run", "--timeout=" + timeout}
		code := Execute(t.Context(), args, Dependencies{In: &panicReader{}, Out: &out, Err: io.Discard, LookupEnv: environmentLookup, Transport: panicRoundTripper{}})
		if code != 2 || !strings.Contains(out.String(), `"failed_step": "migrate_preflight"`) {
			t.Errorf("--timeout=%q: exit %d, %s", timeout, code, &out)
		}
	}
}

func TestSandboxConfigurationSchemaIsOfflineAndSeparatesCheckFromTest(t *testing.T) {
	result := executeSchemaForTest(t, "schema", "--command", "sandbox.config")
	var envelope schemaEnvelope
	if json.Unmarshal([]byte(result.output), &envelope) != nil || len(envelope.Data.Commands) != 6 {
		t.Fatal("sandbox config group or children missing")
	}
	for _, command := range envelope.Data.Commands {
		if (command.Name == "sandbox.config.check" || command.Name == "sandbox.config.update" || command.Name == "sandbox.config.test") && !strings.Contains(command.Examples, "e2b_source") {
			t.Fatalf("missing E2B source example for %s", command.Name)
		}
		switch command.Name {
		case "sandbox.config.check":
			if command.Mutating || command.RequiresYes || !command.RequiresSavedContext || !command.RequiresWorkspaceBind || !strings.Contains(command.Examples, "--e2b-api-key-env") {
				t.Fatalf("incorrect draft check contract: %#v", command)
			}
		case "sandbox.config.test", "sandbox.config.update", "sandbox.config.reset":
			if !command.Mutating || !command.RequiresYes || !command.SupportsDryRun || !hasFlag(command.Flags, "yes", "local", false) {
				t.Fatalf("confirmation or dry-run contract missing: %#v", command)
			}
			if command.Name == "sandbox.config.reset" && (!command.Destructive || !command.RequiresSavedContext || !command.RequiresWorkspaceBind || !reflect.DeepEqual(command.Operations, operationIDs("workspace.sandbox.reset", readbackID("workspace.sandbox.get")))) {
				t.Fatalf("reset write/readback contract missing: %#v", command)
			}
		}
	}
}

func TestMCPTestSchemaDescribesSavedAndDraftTargets(t *testing.T) {
	value := executeSchemaForTest(t, "schema", "--command", "mcp-server.test")
	var envelope schemaEnvelope
	if err := json.Unmarshal([]byte(value.output), &envelope); err != nil || len(envelope.Data.Commands) != 1 {
		t.Fatal("missing MCP test schema")
	}
	command := envelope.Data.Commands[0]
	if command.Arguments.Min != 0 || command.Arguments.Max != 1 || !strings.Contains(command.Examples, "test --file") || !hasFlag(command.Flags, "file", "local", false) {
		t.Fatalf("invalid MCP test inputs: %#v", command)
	}
	for _, operation := range command.Operations {
		if operation.ID == "mcp_server.get" && operation.When != nil && operation.When.Argument == "server-name" && operation.When.Present && operation.When.NotEquals == "_" {
			return
		}
	}
	t.Fatal("saved configuration lookup must require a named target")
}

func TestListFilterPreservesGroupsAndNumericIDs(t *testing.T) {
	value, err := applyListView(app.Result{Data: map[string]any{"models": map[string]any{"llm": []any{map[string]any{"id": json.Number("9007199254740993"), "name": "DeepSeek"}, map[string]any{"name": "Other"}}, "embedding": []any{}}}}, listViewOptions{key: "models", filter: "deepseek"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(value.Data)
	if !strings.Contains(string(encoded), "9007199254740993") || strings.Contains(string(encoded), "Other") || !strings.Contains(string(encoded), `"embedding":[]`) {
		t.Fatalf("filter changed data: %s", encoded)
	}
	if value.Meta["list_selection"].(map[string]any)["total"] != 2 {
		t.Fatal("missing client-side counts")
	}
}

func TestCurrentContextAndOfflineCompletionUseSelectedConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.yaml")
	if err := os.WriteFile(path, []byte("version: 1\ncurrent_context: local\ncontexts:\n  local:\n    endpoint: http://127.0.0.1:5300\n    credential:\n      type: env\n      name: LOCAL_KEY\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"context", "show", "-o", "json"}, {"__complete", "--context", "lo"}, {"__complete", "model", "list", "--type", "l"}, {"task", "get", "invalid", "-o", "json"}} {
		var out, diagnostic bytes.Buffer
		code := executeChinese(context.Background(), args, Dependencies{Out: &out, Err: &diagnostic, LookupEnv: func(key string) (string, bool) {
			value, ok := map[string]string{"LANGBOT_CONFIG": path, "LOCAL_KEY": "never-print-this-key"}[key]
			return value, ok
		}, DefaultConfigPath: func() (string, error) { panic("custom config ignored") }, Transport: panicRoundTripper{}})
		if strings.Contains(out.String(), "never-print-this-key") {
			t.Fatal("key leaked")
		}
		if args[0] == "context" {
			if code != 0 || !strings.Contains(out.String(), `"credential_state": "available"`) || !strings.Contains(out.String(), `"config_file"`) {
				t.Fatalf("bad context: %d %s", code, &out)
			}
		} else if args[0] == "task" {
			if code != 2 || !strings.Contains(out.String(), "非负整数") {
				t.Fatalf("invalid task was not rejected offline: %s", &out)
			}
		} else {
			want := "local"
			if args[1] == "model" {
				want = "llm"
			}
			if code != 0 || !strings.Contains(out.String(), want) {
				t.Fatalf("completion failed: %s", &out)
			}
		}
	}
}

type schemaEnvelope struct {
	OK    bool             `json:"ok"`
	Data  schemaDocument   `json:"data"`
	Error *schemaTestError `json:"error"`
}

type schemaTestError struct {
	Type string `json:"type"`
}

func TestSchemaIsOfflineStableAndDescribesCommands(t *testing.T) {
	first := executeSchemaForTest(t, "schema")
	second := executeSchemaForTest(t, "schema")
	if first.code != 0 || second.code != 0 {
		t.Fatalf("schema exit codes = %d, %d", first.code, second.code)
	}
	if first.output != second.output {
		t.Fatal("schema output is not stable")
	}
	var envelope schemaEnvelope
	if err := json.Unmarshal([]byte(first.output), &envelope); err != nil {
		t.Fatalf("schema output is not JSON: %v", err)
	}
	if !envelope.OK || envelope.Data.SchemaVersion != 1 || envelope.Data.CLIVersion != "test" {
		t.Fatalf("unexpected schema envelope: %s", first.output)
	}
	if envelope.Data.ExitCodes["input"] != 2 || envelope.Data.ExitCodes["network"] != 7 {
		t.Fatalf("stable exit codes missing: %#v", envelope.Data.ExitCodes)
	}
	commands := indexSchemaCommands(envelope.Data.Commands)
	for _, name := range []string{"bot.create", "bot.delete", "knowledge-base.ingest", "bot.list"} {
		if _, ok := commands[name]; !ok {
			t.Fatalf("schema is missing %s", name)
		}
	}
	create := commands["bot.create"]
	if create.DefaultOutput != "default" || !containsString(create.MachineOutputs, "json") || !containsString(create.MachineOutputs, "yaml") {
		t.Fatalf("resource output contract is inaccurate: %#v", create)
	}
	if !create.Mutating || !create.RequiresConnection || !create.RequiresSavedContext || !create.SupportsDryRun || create.RequiresYes {
		t.Fatalf("unexpected bot.create metadata: %#v", create)
	}
	if !hasFlag(create.Flags, "file", "local", true) || !hasFlag(create.Flags, "dry-run", "local", false) || !hasFlag(create.Flags, "output", "inherited", false) {
		t.Fatalf("bot.create flags are incomplete: %#v", create.Flags)
	}
	outputFlag, ok := findFlag(create.Flags, "output")
	if !ok || outputFlag.Default != nil || !reflect.DeepEqual(outputFlag.Enum, []string{"json", "yaml", "yml"}) {
		t.Fatalf("output flag schema is inaccurate: %#v", outputFlag)
	}
	if len(create.InputConflicts) != 1 || !hasConflictOperand(create.InputConflicts[0].Operands, "api-key-stdin", true) || !hasConflictOperand(create.InputConflicts[0].Operands, "file", "-") {
		t.Fatalf("stdin conflict is missing: %#v", create.InputConflicts)
	}
	deleteCommand := commands["bot.delete"]
	if !deleteCommand.Destructive || !deleteCommand.RequiresYes || !hasFlag(deleteCommand.Flags, "yes", "local", false) {
		t.Fatalf("unexpected bot.delete metadata: %#v", deleteCommand)
	}
	ingest := commands["knowledge-base.ingest"]
	if !reflect.DeepEqual(ingest.RequiredOneOf, [][]string{{"file", "dir", "artifact"}}) || !hasFlag(ingest.Flags, "file", "local", false) || !hasFlag(ingest.Flags, "dir", "local", false) || !hasFlag(ingest.Flags, "artifact", "local", false) || !strings.Contains(ingest.Examples, "--artifact") {
		t.Fatalf("ingest input alternatives are missing: %#v", ingest)
	}
	if !ingest.Mutating || !ingest.SupportsDryRun || !ingest.SupportsWait || len(ingest.Operations) < 3 {
		t.Fatalf("knowledge-base.ingest metadata is incomplete: %#v", ingest)
	}
	resume, resumeExists := findFlag(ingest.Flags, "resume")
	if !hasFlag(ingest.Flags, "journal", "local", false) || !resumeExists || resume.Applicability == nil || resume.Applicability.When == nil || resume.Applicability.When.Flag != "journal" || resume.Applicability.When.NotEquals != "" {
		t.Fatalf("journal resume schema is incomplete: %#v", ingest.Flags)
	}
	foundJournalReadback := false
	for _, operation := range ingest.Operations {
		if operation.ID == "knowledge_base.file.list" && operation.When != nil && operation.When.Flag == "journal" && operation.When.NotEquals == "" {
			foundJournalReadback = true
		}
	}
	if !foundJournalReadback {
		t.Fatalf("journal document verification operation is missing: %#v", ingest.Operations)
	}
	for _, pair := range [][2]schemaOperand{
		{{Flag: "dry-run", Equals: true}, {Flag: "wait", Equals: true}},
		{{Flag: "artifact", Present: true}, {Flag: "file", Present: true}},
		{{Flag: "artifact", Present: true}, {Flag: "dir", Present: true}},
		{{Flag: "artifact", Present: true}, {Flag: "journal", Present: true}},
		{{Flag: "artifact", Present: true}, {Flag: "resume", Present: true}},
	} {
		if !slices.ContainsFunc(ingest.InputConflicts, func(conflict schemaConflict) bool {
			return len(conflict.Operands) == 2 && slices.Contains(conflict.Operands, pair[0]) && slices.Contains(conflict.Operands, pair[1])
		}) {
			t.Fatalf("ingest conflict missing for %s and %s: %#v", pair[0].Flag, pair[1].Flag, ingest.InputConflicts)
		}
	}
	upload := commands["skill.install.upload"]
	github := commands["plugin.install.github"]
	if !reflect.DeepEqual(github.RequiredOneOf, [][]string{{"file", "branch"}}) || !hasFlag(github.Flags, "file", "local", false) || !strings.Contains(github.Examples, "--branch") {
		t.Fatalf("GitHub install alternatives are missing: %#v", github)
	}
	if !reflect.DeepEqual(upload.RequiredOneOf, [][]string{{"file", "dir"}}) || !hasFlag(upload.Flags, "file", "local", false) || !hasFlag(upload.Flags, "dir", "local", false) || !strings.Contains(upload.Examples, "--dir") {
		t.Fatalf("Skill upload input alternatives are missing: %#v", upload)
	}
	if len(upload.InputConflicts) != 1 || !reflect.DeepEqual(upload.InputConflicts[0].Operands, []schemaOperand{{Flag: "file", Present: true}, {Flag: "dir", Present: true}}) {
		t.Fatalf("Skill upload file/dir conflict is missing: %#v", upload.InputConflicts)
	}
	if !hasFlag(commands["skill.file.write"].Flags, "base-revision", "local", false) || !strings.Contains(commands["skill.file.write"].Examples, "--base-revision") || !hasFlag(commands["skill.package.get"].Flags, "out-file", "local", false) {
		t.Fatal("Skill revision or package download flags are missing")
	}
	if !strings.Contains(commands["skill.update"].Examples, "base_revision") || !strings.Contains(commands["bot.get"].Examples, "event_bindings") || strings.Contains(commands["bot.get"].Examples, "use_pipeline_uuid") {
		t.Fatal("Skill revision or bot binding examples are inaccurate")
	}
	debug := commands["agent.debug"]
	if !strings.Contains(debug.Examples, "--message") || !strings.Contains(debug.Examples, "--file") {
		t.Fatalf("Agent debug input examples are missing: %#v", debug.Examples)
	}
	if !debug.Mutating || !debug.RequiresYes || !debug.RequiresSavedContext || !debug.RequiresWorkspaceBind || !reflect.DeepEqual(debug.RequiredOneOf, [][]string{{"message", "file"}}) || !hasFlag(debug.Flags, "message", "local", false) || !hasFlag(debug.Flags, "file", "local", false) {
		t.Fatalf("Agent debug input alternatives are incomplete: %#v", debug)
	}
	if len(debug.InputConflicts) != 2 || !reflect.DeepEqual(debug.InputConflicts[0].Operands, []schemaOperand{{Flag: "message", Present: true}, {Flag: "file", Present: true}}) || !hasConflictOperand(debug.InputConflicts[1].Operands, "api-key-stdin", true) || !hasConflictOperand(debug.InputConflicts[1].Operands, "file", "-") {
		t.Fatalf("Agent debug input conflicts are incomplete: %#v", debug.InputConflicts)
	}
	if !commands["model.create"].OperationTemplateIsModel() {
		t.Fatalf("model.create must describe its type-dependent operation: %#v", commands["model.create"])
	}
	if !hasOperationRole(create.Operations, "bot.get", "readback") || !hasOperationRole(commands["model.test"].Operations, "model.{type}.get", "precondition") || !hasOperationRole(commands["knowledge-base.file.delete"].Operations, "knowledge_base.file.list", "readback") {
		t.Fatalf("readback operation metadata is incomplete")
	}
	if commands["bot.list"].Mutating || len(commands["bot.list"].Operations) != 1 {
		t.Fatalf("bot.list must be a read operation: %#v", commands["bot.list"])
	}
	for _, name := range []string{"context.check", "capabilities"} {
		if !commands[name].RequiresConnection {
			t.Fatalf("%s must declare a connection requirement", name)
		}
	}
	if !commands["status"].RequiresConnection || !commands["doctor"].RequiresConnection {
		t.Fatalf("status/doctor must resolve an Active Environment: status=%#v doctor=%#v", commands["status"], commands["doctor"])
	}
	for _, name := range []string{"status", "doctor"} {
		for _, operation := range []string{"system.info", "system.context", "system.capabilities"} {
			if !hasOperationID(commands[name].Operations, operation) {
				t.Fatalf("%s is missing discovery operation %s: %#v", name, operation, commands[name].Operations)
			}
		}
		flags := indexSchemaFlags(commands[name].Flags)
		if flags["timeout"].Applicability != nil {
			t.Fatalf("%s must accept the global timeout: %#v", name, flags["timeout"])
		}
		for _, flag := range []string{"config", "context", "endpoint", "api-key-stdin"} {
			if flags[flag].Applicability != nil {
				t.Fatalf("%s must accept Active Environment selector %s: %#v", name, flag, flags[flag])
			}
		}
	}
	if _, exists := commands["deployment"]; exists {
		t.Fatal("instance selection must reuse the context command group")
	}
	if !hasFlag(commands["context.list"].Flags, "discover", "local", false) {
		t.Fatal("context.list must expose optional local discovery")
	}
	install := commands["install"]
	for _, name := range []string{"project", "plugin-debug-port", "adapter-ports"} {
		if !hasFlag(install.Flags, name, "local", false) {
			t.Fatalf("install is missing network configuration flag %s", name)
		}
	}
	installFlags := indexSchemaFlags(install.Flags)
	if installFlags["project"].Default != "langbot-lbctl" || installFlags["plugin-debug-port"].Default != float64(5401) || !reflect.DeepEqual(installFlags["adapter-ports"].Default, []any{"2280-2285:2280-2285"}) {
		t.Fatalf("install publication defaults are inaccurate: %#v", installFlags)
	}
	if !install.Mutating || !install.SupportsDryRun || install.RequiresConnection || !isRejected(install.Flags, "context") || !isRejected(install.Flags, "endpoint") || !isRejected(install.Flags, "api-key-stdin") {
		t.Fatalf("install lifecycle contract is inaccurate: %#v", install)
	}
	adopt := commands["adopt"]
	if !adopt.Mutating || !adopt.RequiresConnection || !hasFlag(adopt.Flags, "endpoint", "inherited", true) || !hasFlag(adopt.Flags, "file", "local", true) || !hasFlag(adopt.Flags, "project", "local", true) || !isRejected(adopt.Flags, "context") {
		t.Fatalf("adopt lifecycle contract is inaccurate: %#v", adopt)
	}
	for _, name := range []string{"start", "stop", "restart"} {
		if !commands[name].Mutating || commands[name].RequiresYes {
			t.Fatalf("%s lifecycle contract is inaccurate: %#v", name, commands[name])
		}
	}
	for _, action := range []string{"status", "enable", "disable"} {
		entry := commands["autostart."+action]
		if entry.Mutating != (action != "status") || entry.RequiresConnection || !hasFlag(entry.Flags, "name", "local", false) || !isRejected(entry.Flags, "endpoint") {
			t.Fatalf("autostart.%s contract is inaccurate: %#v", action, entry)
		}
	}
	uninstall := commands["uninstall"]
	if !uninstall.Mutating || !uninstall.Destructive || !uninstall.RequiresYes || !hasFlag(uninstall.Flags, "yes", "local", false) || !hasFlag(uninstall.Flags, "purge-data", "local", false) {
		t.Fatalf("uninstall lifecycle contract is inaccurate: %#v", uninstall)
	}
	logs := commands["logs"]
	if logs.Mutating || len(logs.InputConflicts) != 1 || !hasConflictOperand(logs.InputConflicts[0].Operands, "follow", true) || !hasConflictOperand(logs.InputConflicts[0].Operands, "output", "yaml") {
		t.Fatalf("logs lifecycle contract is inaccurate: %#v", logs)
	}
	if len(logs.ConditionalOutputs) != 2 || logs.ConditionalOutputs[0].Encoding != "text-lines" || logs.ConditionalOutputs[1].Encoding != "json-lines" {
		t.Fatalf("logs follow output contract is missing: %#v", logs.ConditionalOutputs)
	}
	if !hasOperationID(commands["context.check"].Operations, "system.info") || !hasOperationID(commands["context.check"].Operations, "system.context") || hasOperationID(commands["context.check"].Operations, "system.capabilities") {
		t.Fatalf("context.check operation metadata is inaccurate: %#v", commands["context.check"].Operations)
	}
	if !hasOperationID(commands["capabilities"].Operations, "system.context") || !hasOperationID(commands["capabilities"].Operations, "system.capabilities") {
		t.Fatalf("capabilities operation metadata is incomplete: %#v", commands["capabilities"].Operations)
	}
	scan := commands["provider.scan-models"]
	if !scan.SupportsDryRun || !scan.RequiresSavedContext {
		t.Fatalf("provider scan metadata is inaccurate: %#v", scan)
	}
	if !commands["model.test"].Mutating || !commands["model.test"].SupportsDryRun || !commands["model.test"].RequiresSavedContext {
		t.Fatalf("model test metadata is inaccurate: %#v", commands["model.test"])
	}
	testModel := commands["model.test"]
	if testModel.Arguments.Min != 0 || testModel.Arguments.Max != 1 || !strings.Contains(testModel.Examples, "--file draft.yaml") {
		t.Fatalf("model draft test is missing from schema: %#v", testModel)
	}
	for _, op := range testModel.Operations {
		if op.Template == "model.{type}.get" && (op.When == nil || op.When.Argument != "uuid" || !op.When.Present || op.When.NotEquals != "_") {
			t.Fatalf("model.get must be conditional on a saved target: %#v", op)
		}
	}
	if envelope.Data.ExitCodes["server"] != 10 || envelope.Data.ExitCodes["result_unknown"] != 7 || envelope.Data.ExitCodeDescriptions["internal"] == "" {
		t.Fatalf("error exit code definitions are incomplete: %#v %#v", envelope.Data.ExitCodes, envelope.Data.ExitCodeDescriptions)
	}
	for name := range envelope.Data.ExitCodes {
		if envelope.Data.ExitCodeDescriptions[name] == "" {
			t.Fatalf("exit code %s is missing a description", name)
		}
	}
	contextList := commands["context.list"]
	if contextList.RequiresConnection || contextList.RequiresSavedContext || contextList.RequiresWorkspaceBind || !isRejected(contextList.Flags, "api-key-stdin") || !isRejected(contextList.Flags, "endpoint") {
		t.Fatalf("context.list applicability is inaccurate: %#v", contextList)
	}
	version := commands["version"]
	if version.DefaultOutput != "default" {
		t.Fatalf("version default output = %q, want default", version.DefaultOutput)
	}
	if !isConditional(version.Flags, "endpoint", "server", true) || !isConditional(version.Flags, "api-key-stdin", "server", true) {
		t.Fatalf("version applicability is inaccurate: %#v", version)
	}
	if commands["schema"].DefaultOutput != "json" || commands["schema"].OutputEnvelope != "result-envelope" {
		t.Fatalf("schema output contract is inaccurate: %#v", commands["schema"])
	}
	completion := commands["completion.bash"]
	if completion.DefaultOutput != "shell" || len(completion.MachineOutputs) != 0 || completion.OutputEnvelope != "" {
		t.Fatalf("completion output contract is inaccurate: %#v", completion)
	}
	if !isRejected(commands["raw"].Flags, "file") {
		t.Fatalf("raw file flag must be rejected: %#v", commands["raw"].Flags)
	}
	update := commands["context.update"]
	if len(update.InputConflicts) != 2 || !hasConflictOperand(update.InputConflicts[0].Operands, "clear-credential", true) || !hasConflictOperand(update.InputConflicts[1].Operands, "clear-binding", true) {
		t.Fatalf("context.update conflicts are incomplete: %#v", update.InputConflicts)
	}
	check := commands["context.check"]
	if len(check.InputConflicts) != 4 || !hasConflictOperand(check.InputConflicts[0].Operands, "all", true) || !hasConflictArgument(check.InputConflicts[3].Operands, "name") {
		t.Fatalf("context.check conflicts are incomplete: %#v", check.InputConflicts)
	}
}

func containsString(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func TestSchemaCommandFilterAndUnknownCommand(t *testing.T) {
	filtered := executeSchemaForTest(t, "schema", "--command", "bot.create")
	if filtered.code != 0 {
		t.Fatalf("filtered schema exit code = %d: %s", filtered.code, filtered.output)
	}
	var envelope schemaEnvelope
	if err := json.Unmarshal([]byte(filtered.output), &envelope); err != nil {
		t.Fatalf("filtered schema is not JSON: %v", err)
	}
	if len(envelope.Data.Commands) != 1 || envelope.Data.Commands[0].Name != "bot.create" {
		t.Fatalf("unexpected filtered commands: %#v", envelope.Data.Commands)
	}

	unknown := executeSchemaForTest(t, "schema", "--command", "bot.missing")
	if unknown.code != 2 {
		t.Fatalf("unknown schema command exit code = %d, want 2", unknown.code)
	}
	if unknown.output == "" || !strings.Contains(unknown.output, `"type": "input"`) {
		t.Fatalf("unknown schema command did not return input error: %s", unknown.output)
	}
}

func TestSchemaSupportsGlobalOutputFormat(t *testing.T) {
	run := executeSchemaForTest(t, "--output", "yaml", "schema", "--command", "bot.list")
	if run.code != 0 || !strings.Contains(run.output, "schema_version: 1\n") || !strings.Contains(run.output, "ok: true\n") {
		t.Fatalf("unexpected YAML schema output: code=%d output=%s", run.code, run.output)
	}
}

type schemaExecution struct {
	code   int
	output string
}

func executeSchemaForTest(t *testing.T, args ...string) schemaExecution {
	t.Helper()
	var out, diagnostic bytes.Buffer
	code := executeChinese(context.Background(), args, Dependencies{
		In: &panicReader{}, Out: &out, Err: &diagnostic,
		LookupEnv:         func(string) (string, bool) { panic("schema read environment") },
		DefaultConfigPath: func() (string, error) { panic("schema read config") },
		Transport:         panicRoundTripper{}, Version: "test", Commit: "test", BuildDate: "test",
	})
	if diagnostic.Len() != 0 {
		t.Fatalf("schema wrote diagnostics: %s", diagnostic.String())
	}
	return schemaExecution{code: code, output: out.String()}
}

type panicReader struct{}

func (*panicReader) Read([]byte) (int, error) { panic("schema read stdin") }

type panicRoundTripper struct{}

func (panicRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	panic("schema performed network request")
}

func indexSchemaCommands(commands []schemaCommand) map[string]schemaCommand {
	indexed := make(map[string]schemaCommand, len(commands))
	for _, command := range commands {
		indexed[command.Name] = command
	}
	return indexed
}

func hasFlag(flags []schemaFlag, name, scope string, required bool) bool {
	for _, flag := range flags {
		if flag.Name == name && flag.Scope == scope && flag.Required == required {
			return true
		}
	}
	return false
}

func indexSchemaFlags(flags []schemaFlag) map[string]schemaFlag {
	indexed := make(map[string]schemaFlag, len(flags))
	for _, flag := range flags {
		indexed[flag.Name] = flag
	}
	return indexed
}

func findFlag(flags []schemaFlag, name string) (schemaFlag, bool) {
	for _, flag := range flags {
		if flag.Name == name {
			return flag, true
		}
	}
	return schemaFlag{}, false
}

func isRejected(flags []schemaFlag, name string) bool {
	for _, flag := range flags {
		if flag.Name == name && flag.Applicability != nil && flag.Applicability.Status == "rejected" {
			return true
		}
	}
	return false
}

func isConditional(flags []schemaFlag, name, conditionFlag string, conditionValue any) bool {
	for _, flag := range flags {
		if flag.Name == name && flag.Applicability != nil && flag.Applicability.Status == "conditional" && flag.Applicability.When != nil && flag.Applicability.When.Flag == conditionFlag && flag.Applicability.When.Equals == conditionValue {
			return true
		}
	}
	return false
}

func hasConflictOperand(operands []schemaOperand, name string, equals any) bool {
	for _, operand := range operands {
		if operand.Flag == name && operand.Equals == equals {
			return true
		}
	}
	return false
}

func hasConflictArgument(operands []schemaOperand, name string) bool {
	for _, operand := range operands {
		if operand.Argument == name && operand.Present {
			return true
		}
	}
	return false
}

func hasOperationRole(operations []schemaOperation, expected, role string) bool {
	for _, operation := range operations {
		if operation.Role == role && (operation.ID == expected || operation.Template == expected) {
			return true
		}
	}
	return false
}

func (command schemaCommand) OperationTemplateIsModel() bool {
	for _, operation := range command.Operations {
		if operation.Template == "model.{type}.create" && operation.When != nil && operation.When.Flag == "type" && operation.Role == "" {
			return true
		}
	}
	return false
}

func hasOperationID(operations []schemaOperation, expected string) bool {
	for _, operation := range operations {
		if operation.ID == expected {
			return true
		}
	}
	return false
}

var _ io.Reader = (*panicReader)(nil)

func TestKnowledgeBaseFileGetSchemaReusesReadOnlyListCapability(t *testing.T) {
	got := executeSchemaForTest(t, "schema", "--command", "knowledge-base.file.get")
	var envelope schemaEnvelope
	if json.Unmarshal([]byte(got.output), &envelope) != nil || len(envelope.Data.Commands) != 1 {
		t.Fatal(got.output)
	}
	item := envelope.Data.Commands[0]
	if item.Mutating || item.RequiresYes || !item.RequiresConnection || item.RequiresSavedContext || len(item.Operations) != 1 || item.Operations[0].ID != "knowledge_base.file.list" || !strings.Contains(item.Examples, "--as-member") {
		t.Fatal(got.output)
	}
	for _, lang := range []string{"en", "zh-Hans"} {
		var out bytes.Buffer
		code := Execute(context.Background(), []string{"knowledge-base", "file", "get", "--help", "--lang", lang}, Dependencies{Out: &out, Err: io.Discard})
		if code != 0 || !strings.Contains(out.String(), "<kb-id>") || !strings.Contains(out.String(), "<document-id>") {
			t.Fatalf("exit=%d %s", code, &out)
		}
	}
}
