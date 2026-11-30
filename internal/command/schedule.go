package command

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/app"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"
)

func newScheduleCommand(service *app.Service, deps Dependencies, flags *globalFlags) *cobra.Command {
	root := &cobra.Command{Use: "schedule", Short: i18n.T("Manage scheduled tasks"), Args: cobra.NoArgs}

	var status, ownerType, actionType string
	var includeArchived, listJSON bool
	list := &cobra.Command{Use: "list", Short: i18n.T("List scheduled tasks"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if err := validateScheduleFilters(status, ownerType, actionType); err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		setJSONOutput(flags, listJSON)
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ScheduleList(cmd.Context(), status, ownerType, actionType, includeArchived, connectionOptions(flags))
		})
	}}
	list.Flags().StringVar(&status, "status", "", i18n.T("Filter status"))
	list.Flags().StringVar(&ownerType, "owner-type", "", i18n.T("Filter owner type: user, plugin or workflow"))
	list.Flags().StringVar(&ownerType, "source", "", i18n.T("Alias for --owner-type"))
	list.Flags().StringVar(&actionType, "action-type", "", i18n.T("Filter action type"))
	list.Flags().BoolVar(&includeArchived, "include-archived", false, i18n.T("Include archived schedules"))
	list.Flags().BoolVar(&listJSON, "json", false, i18n.T("Output JSON"))
	root.AddCommand(list)

	var getJSON bool
	get := &cobra.Command{Use: "get <uuid>", Short: i18n.T("Read a scheduled task"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		setJSONOutput(flags, getJSON)
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ScheduleGet(cmd.Context(), args[0], connectionOptions(flags))
		})
	}}
	get.Flags().BoolVar(&getJSON, "json", false, i18n.T("Output JSON"))
	root.AddCommand(get)

	var previewFile, previewCron, previewInterval, previewRunAt, previewTimezone string
	var previewCount int
	var previewJSON bool
	preview := &cobra.Command{Use: "preview", Short: i18n.T("Preview future schedule runs"), Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if previewCount < 1 || previewCount > 100 {
			return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("count must be 1..100")))
		}
		setJSONOutput(flags, previewJSON)
		body, err := scheduleBody(previewFile, previewCron, previewInterval, previewRunAt, previewTimezone, "", "", "", "", "", "", "", "", "", "", "")
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		body["count"] = previewCount
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.SchedulePreview(cmd.Context(), body, connectionOptions(flags))
		})
	}}
	preview.Flags().StringVar(&previewFile, "file", "", i18n.T("JSON/YAML request body file"))
	preview.Flags().StringVar(&previewCron, "cron", "", i18n.T("Cron expression"))
	preview.Flags().StringVar(&previewInterval, "interval", "", i18n.T("Interval in seconds"))
	preview.Flags().StringVar(&previewRunAt, "run-at", "", i18n.T("One-shot RFC3339 time"))
	preview.Flags().StringVar(&previewTimezone, "timezone", "", i18n.T("IANA timezone"))
	preview.Flags().IntVar(&previewCount, "count", 3, i18n.T("Number of future runs"))
	preview.Flags().BoolVar(&previewJSON, "json", false, i18n.T("Output JSON"))
	root.AddCommand(preview)

	root.AddCommand(newScheduleWriteCommand(service, deps, flags, "create", false))
	root.AddCommand(newScheduleWriteCommand(service, deps, flags, "update", true))

	for _, action := range []string{"pause", "resume", "archive"} {
		root.AddCommand(newScheduleActionCommand(service, deps, flags, action))
	}
	var deleteYes, deleteJSON bool
	deleteCommand := &cobra.Command{Use: "delete <uuid>", Short: i18n.T("Delete a scheduled task"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		setJSONOutput(flags, deleteJSON)
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ScheduleDelete(cmd.Context(), args[0], deleteYes, connectionOptions(flags))
		})
	}}
	deleteCommand.Flags().BoolVar(&deleteYes, "yes", false, i18n.T("Confirm deletion"))
	deleteCommand.Flags().BoolVar(&deleteJSON, "json", false, i18n.T("Output JSON"))
	root.AddCommand(deleteCommand)

	var triggerWait, triggerJSON bool
	trigger := &cobra.Command{Use: "trigger <uuid>", Short: i18n.T("Run a scheduled task now"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		setJSONOutput(flags, triggerJSON)
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ScheduleTrigger(cmd.Context(), args[0], triggerWait, connectionOptions(flags))
		})
	}}
	trigger.Flags().BoolVar(&triggerWait, "wait", false, i18n.T("Wait for the run to finish"))
	trigger.Flags().BoolVar(&triggerJSON, "json", false, i18n.T("Output JSON"))
	root.AddCommand(trigger)

	var runsLimit int
	var runsJSON bool
	runs := &cobra.Command{Use: "runs <uuid>", Short: i18n.T("List scheduled task runs"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		setJSONOutput(flags, runsJSON)
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ScheduleRuns(cmd.Context(), args[0], runsLimit, connectionOptions(flags))
		})
	}}
	runs.Flags().IntVar(&runsLimit, "limit", 20, i18n.T("Maximum runs to return"))
	runs.Flags().BoolVar(&runsJSON, "json", false, i18n.T("Output JSON"))
	root.AddCommand(runs)

	var cancelJSON bool
	cancel := &cobra.Command{Use: "run-cancel <uuid> <run-uuid>", Short: i18n.T("Cancel a scheduled task run"), Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		setJSONOutput(flags, cancelJSON)
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ScheduleRunCancel(cmd.Context(), args[0], args[1], connectionOptions(flags))
		})
	}}
	cancel.Flags().BoolVar(&cancelJSON, "json", false, i18n.T("Output JSON"))
	root.AddCommand(cancel)
	return root
}

func newScheduleActionCommand(service *app.Service, deps Dependencies, flags *globalFlags, action string) *cobra.Command {
	var runAt string
	var jsonOutput bool
	command := &cobra.Command{Use: action + " <uuid>", Short: i18n.T("Change scheduled task state"), Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		setJSONOutput(flags, jsonOutput)
		body := map[string]any{}
		if action == "resume" && strings.TrimSpace(runAt) != "" {
			body["run_at"] = runAt
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			return service.ScheduleAction(cmd.Context(), "schedule."+action, args[0], action, body, connectionOptions(flags))
		})
	}}
	if action == "resume" {
		command.Flags().StringVar(&runAt, "run-at", "", i18n.T("New RFC3339 time for an expired one-shot schedule"))
	}
	command.Flags().BoolVar(&jsonOutput, "json", false, i18n.T("Output JSON"))
	return command
}

func newScheduleWriteCommand(service *app.Service, deps Dependencies, flags *globalFlags, name string, update bool) *cobra.Command {
	var file, scheduleType, cron, interval, runAt, timezone, scheduleName, description, actionType, actionSpec string
	var agentUUID, prompt, botUUID, targetType, targetID, message string
	var jsonOutput bool
	use := name
	if update {
		use += " <uuid>"
	}
	command := &cobra.Command{Use: use, Short: i18n.T("Write a scheduled task"), Args: func(cmd *cobra.Command, args []string) error {
		if update {
			return cobra.ExactArgs(1)(cmd, args)
		}
		return cobra.NoArgs(cmd, args)
	}, RunE: func(cmd *cobra.Command, args []string) error {
		setJSONOutput(flags, jsonOutput)
		body, err := scheduleBody(file, cron, interval, runAt, timezone, scheduleType, scheduleName, description, actionType, actionSpec, agentUUID, prompt, botUUID, targetType, targetID, message)
		if err != nil {
			return emitCommand(deps, flags, app.Result{}, err)
		}
		if !update && body["action_spec"] == nil && body["action_spec_json"] == nil {
			return emitCommand(deps, flags, app.Result{}, result.New("input", i18n.T("create requires --action-spec or an action convenience option")))
		}
		return emitCall(deps, flags, func() (app.Result, error) {
			if update {
				return service.ScheduleUpdate(cmd.Context(), args[0], body, connectionOptions(flags))
			}
			return service.ScheduleCreate(cmd.Context(), body, connectionOptions(flags))
		})
	}}
	command.Flags().StringVar(&file, "file", "", i18n.T("JSON/YAML request body file"))
	command.Flags().StringVar(&scheduleType, "type", "", i18n.T("Schedule type: cron, interval or once"))
	command.Flags().StringVar(&cron, "cron", "", i18n.T("Cron expression"))
	command.Flags().StringVar(&interval, "interval", "", i18n.T("Interval in seconds"))
	command.Flags().StringVar(&runAt, "run-at", "", i18n.T("One-shot RFC3339 time"))
	command.Flags().StringVar(&timezone, "timezone", "", i18n.T("IANA timezone"))
	command.Flags().StringVar(&scheduleName, "name", "", i18n.T("Schedule name"))
	command.Flags().StringVar(&description, "description", "", i18n.T("Schedule description"))
	command.Flags().StringVar(&actionType, "action-type", "", i18n.T("Action type"))
	command.Flags().StringVar(&actionSpec, "action-spec", "", i18n.T("Action JSON or @file"))
	command.Flags().StringVar(&agentUUID, "agent-uuid", "", i18n.T("Agent UUID convenience option"))
	command.Flags().StringVar(&prompt, "prompt", "", i18n.T("Agent prompt convenience option"))
	command.Flags().StringVar(&botUUID, "bot-uuid", "", i18n.T("Bot UUID convenience option"))
	command.Flags().StringVar(&targetType, "target-type", "", i18n.T("Bot target type"))
	command.Flags().StringVar(&targetID, "target-id", "", i18n.T("Bot target ID"))
	command.Flags().StringVar(&message, "message", "", i18n.T("Bot message convenience option"))
	command.Flags().BoolVar(&jsonOutput, "json", false, i18n.T("Output JSON"))
	return command
}

func scheduleBody(file, cron, interval, runAt, timezone, scheduleType, name, description, actionType, actionSpec, agentUUID, prompt, botUUID, targetType, targetID, message string) (map[string]any, error) {
	body := map[string]any{}
	if strings.TrimSpace(file) != "" {
		loaded, err := loadScheduleFile(file)
		if err != nil {
			return nil, err
		}
		body = loaded
	}
	set := func(key, value string) {
		if strings.TrimSpace(value) != "" {
			body[key] = value
		}
	}
	set("name", name)
	set("description", description)
	set("timezone", timezone)
	set("schedule_type", scheduleType)
	if cron != "" {
		body["schedule_type"], body["cron_expression"] = "cron", cron
	}
	if interval != "" {
		seconds, err := strconv.Atoi(interval)
		if err != nil || seconds < 1 {
			return nil, result.New("input", "interval must be a positive number of seconds")
		}
		body["schedule_type"], body["interval_seconds"] = "interval", seconds
	}
	if runAt != "" {
		body["schedule_type"], body["run_at"] = "once", runAt
	}
	if cron != "" && interval != "" || cron != "" && runAt != "" || interval != "" && runAt != "" {
		return nil, result.New("input", "cron, interval and run-at are mutually exclusive")
	}
	set("action_type", actionType)
	if strings.TrimSpace(actionSpec) != "" {
		parsed, err := parseActionSpec(actionSpec)
		if err != nil {
			return nil, err
		}
		body["action_spec"] = parsed
		if actionType == "" {
			if kind, ok := parsed["type"].(string); ok {
				body["action_type"] = kind
			}
		}
	}
	if agentUUID != "" || prompt != "" {
		body["action_spec"] = map[string]any{"type": "agent", "agent_uuid": agentUUID, "prompt_template": prompt}
		body["action_type"] = "agent"
	}
	if botUUID != "" || targetType != "" || targetID != "" || message != "" {
		body["action_spec"] = map[string]any{"type": "bot_message", "bot_uuid": botUUID, "target": map[string]any{"target_type": targetType, "target_id": targetID}, "message_chain": []map[string]any{{"type": "Plain", "text": message}}}
		body["action_type"] = "bot_message"
	}
	if body["action_spec"] == nil && strings.TrimSpace(actionSpec) == "" && (agentUUID == "" && botUUID == "") {
		if _, creatingType := body["action_type"]; creatingType {
			return nil, result.New("input", "action-spec is required")
		}
	}
	return body, nil
}

func validateScheduleFilters(status, ownerType, actionType string) error {
	if status != "" && !scheduleContainsString([]string{"active", "paused", "completed", "needs_rebind", "archived"}, status) {
		return result.New("input", "unsupported schedule status")
	}
	if ownerType != "" && !scheduleContainsString([]string{"user", "plugin", "workflow"}, ownerType) {
		return result.New("input", "owner-type must be user, plugin or workflow")
	}
	if actionType != "" && !scheduleContainsString([]string{"agent", "workflow", "bot_message", "plugin_handler", "box_script"}, actionType) {
		return result.New("input", "unsupported schedule action type")
	}
	return nil
}

func scheduleContainsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func loadScheduleFile(path string) (map[string]any, error) {
	if path == "-" {
		return nil, result.New("input", "schedule --file - is not available with this command entrypoint")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, result.New("input", "unable to read schedule file")
	}
	var body map[string]any
	if err := json.Unmarshal(data, &body); err != nil {
		if yamlErr := yaml.Unmarshal(data, &body); yamlErr != nil || body == nil {
			return nil, result.New("input", "schedule file must contain a YAML or JSON object")
		}
	}
	return body, nil
}

func parseActionSpec(value string) (map[string]any, error) {
	if strings.HasPrefix(value, "@") {
		data, err := os.ReadFile(strings.TrimPrefix(value, "@"))
		if err != nil {
			return nil, result.New("input", "unable to read action-spec file")
		}
		value = string(data)
	}
	var spec map[string]any
	if err := json.Unmarshal([]byte(value), &spec); err != nil || spec == nil {
		return nil, result.New("input", "action-spec must be a JSON object or @file")
	}
	return spec, nil
}

func setJSONOutput(flags *globalFlags, enabled bool) {
	if enabled {
		flags.output, flags.outputSet = "json", true
	}
}
