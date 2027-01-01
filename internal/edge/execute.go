package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/langbot-app/langbot-cli/internal/harness"
	"github.com/langbot-app/langbot-cli/internal/result"
)

const instructions = `# LangBot run tools
Use lbctl run --help and lbctl run resources list -o json to discover the current grants.
Use only lbctl run commands. Do not print credentials or send them to other tools.
Pass an object via --json or --json - for stdin. Example: lbctl run history list --json '{"limit":10}'.
Use lbctl run knowledge list to get kb_id, then knowledge search with kb_id/query/top_k or knowledge read with kb_id and chunk_id/document_id.
Use knowledge edit only if explicitly requested, with kb_id and arguments {file_id, expected_version, old_text, new_text}.
Use lbctl run tool call with name/arguments or workspace call with operation_id/arguments. Check --help for request examples.
Read skills with lbctl run skill list then lbctl run skill read NAME.
Files are relative to LBCTL_RUN_DIR. Send a file in two steps:
lbctl run output upload report.pdf --upload-id report -o json
lbctl run reply files FILE_ID
Reuse the same upload ID with identical bytes for a retry. Do not repeat a reply with unknown outcome.
`

func (r Runtime) execute(ctx context.Context, f frame, session string, steer <-chan harness.Steer, send func(any) error) (runErr error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !slices.Contains(r.Policy.ids(), f.Harness.ID) || f.Token == r.Key || r.Workspace != "" && f.Workspace != r.Workspace {
		return result.New("permission", "Unregistered harness or invalid run scope")
	}
	if err := harness.Validate(r.Policy.Policy, f.Harness, r.Policy.Root); err != nil {
		return result.New("permission", "The local policy did not authorize this harness")
	}
	// Scope stable working directories by Core, Workspace, agent and session.
	// Core cannot supply a local path, even in an attachment descriptor.
	dir := filepath.Join(r.Policy.Root, session)
	client, err := NewClient(r.URL, f.RunID, f.Token, dir, nil)
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.New("invalid session directory")
	}
	if err = harness.Validate(r.Policy.Policy, f.Harness, dir); err != nil {
		return err
	}
	project, err := client.localRoot()
	if err != nil {
		return err
	}
	defer project.Close()
	inbox, err := os.MkdirTemp(dir, ".lbctl-inbox-")
	if err != nil {
		return err
	}
	defer func() {
		if err := removeTree(project, filepath.Base(inbox)); err != nil {
			runErr = result.New("recovery_required", "Failed to remove the run inbox and Skill projections")
		}
	}()
	skill := filepath.Join(inbox, "SKILL.md")
	if err = os.WriteFile(skill, []byte(instructions), 0400); err != nil {
		return err
	}
	if len(f.Attachments) > 20 {
		return errors.New("too many attachments")
	}
	remaining := int64(300 << 20)
	inputs := make([]map[string]any, 0, len(f.Attachments))
	for i, item := range f.Attachments {
		name := filepath.Base(strings.ReplaceAll(item.Name, "\\", "/"))
		if name == "" || len(name) > 160 || strings.IndexFunc(name, unicode.IsControl) >= 0 || strings.Contains(name, ":") {
			name = "file"
		}
		path := filepath.Join(filepath.Base(inbox), fmt.Sprintf("%02d-%s", i+1, name))
		size, err := client.Download(ctx, item.Ref, path, remaining)
		if err != nil {
			return err
		}
		remaining -= size
		inputs = append(inputs, map[string]any{"ref": item.Ref, "path": path, "size": size})
	}
	description, _ := json.Marshal(inputs)
	prompt := f.Prompt + "\n\nLangBot run tools: read " + skill + ". Input files relative to this session directory: " + string(description)
	if len(f.Resources) > 0 {
		prompt += "\nGranted resources: " + string(f.Resources)
	}
	var answer strings.Builder
	event := func(kind string, data map[string]any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if kind == "run.steer.ack" {
			return send(map[string]any{"type": kind, "run_id": f.RunID, "delivery_id": data["delivery_id"]})
		}
		if kind == "message.delta" {
			text, _ := data["content"].(string)
			if answer.Len()+len(text) > 512<<10 {
				return errors.New("message too large")
			}
			answer.WriteString(text)
		}
		return send(map[string]any{"type": "run.event", "run_id": f.RunID, "event": map[string]any{"type": kind, "data": data}})
	}
	err = harness.Run(ctx, harness.Config{
		Spec: f.Harness, Policy: r.Policy.Policy, Dir: dir, SessionKey: session, Prompt: prompt, MCPServers: f.MCP, Selection: f.Selection,
		Env:   map[string]string{"LBCTL_RUN_ID": f.RunID, "LBCTL_RUN_URL": r.URL, "LBCTL_RUN_TOKEN": f.Token, "LBCTL_RUN_DIR": dir, "LBCTL_RUN_SKILL": skill},
		Steer: steer, Emit: event, Permission: client.permission,
	})
	if err != nil {
		return err
	}
	return event("message.completed", map[string]any{"content": strings.ReplaceAll(answer.String(), f.Token, "[redacted]")})
}

func (c *Client) permission(ctx context.Context, params map[string]any) (string, error) {
	call, _ := params["toolCall"].(map[string]any)
	title, _ := call["title"].(string)
	if title == "" {
		title = "Coding agent requests permission"
	}
	options := []map[string]string{}
	choices, _ := params["options"].([]any)
	for _, raw := range choices {
		opt, _ := raw.(map[string]any)
		id, _ := opt["optionId"].(string)
		label, _ := opt["name"].(string)
		if id == "" || strings.Contains(id, c.token) || label == "" {
			return "", errors.New("invalid permission option")
		}
		options = append(options, map[string]string{"id": id, "label": strings.ReplaceAll(label, c.token, "[redacted]")})
	}
	if len(options) == 0 {
		return "", nil
	}
	value, err := c.Call(ctx, "interaction.request", map[string]any{"question": strings.ReplaceAll(title, c.token, "[redacted]"), "options": options})
	if err != nil {
		return "", err
	}
	body, _ := value.(map[string]any)
	id, _ := body["option_id"].(string)
	for _, opt := range options {
		if opt["id"] == id {
			return id, nil
		}
	}
	return "", errors.New("unrecognized permission response")
}
