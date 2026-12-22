package command_test

import (
	"encoding/json"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestHumanHelpHasConsistentLabels(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"bot"}, {"plugin", "install"}, {"bot", "update", "--help"}, {"help", "bot", "update"}, {"completion", "--help"}} {
		code, out, diagnostic := executeCommand(t, nil, args...)
		if code != 0 || diagnostic != "" || !strings.Contains(out, "用法：") || !strings.Contains(out, "选项：") {
			t.Fatalf("help failed: %v code=%d stderr=%q output=%s", args, code, diagnostic, out)
		}
		for _, unexpected := range []string{"Usage:", "Available Commands:", "Global Flags:", "Help about any command", "help for lbctl"} {
			if strings.Contains(out, unexpected) {
				t.Fatalf("untranslated heading %q: %s", unexpected, out)
			}
		}
	}
}

func TestHelpGroupsExamplesAndApplicableFlags(t *testing.T) {
	_, root, _ := executeCommand(t, nil, "--help")
	for _, title := range []string{"连接与诊断：", "资源与内容：", "本机部署：", "工具与自动化："} {
		if !strings.Contains(root, title) {
			t.Fatalf("missing group %s: %s", title, root)
		}
	}
	_, help, _ := executeCommand(t, nil, "bot", "update", "--help")
	for _, part := range []string{"（必填）", "request.yaml", "\"name\":\"my-bot\"", "预检通过不代表"} {
		if !strings.Contains(help, part) {
			t.Fatalf("missing guidance %s: %s", part, help)
		}
	}
	_, local, _ := executeCommand(t, nil, "context", "use", "--help")
	for _, flag := range []string{"--api-key-stdin", "--endpoint", "--context", "--timeout"} {
		if strings.Contains(local, flag) {
			t.Fatalf("inapplicable flag %s: %s", flag, local)
		}
	}
	for _, action := range []string{"scan", "import"} {
		_, help, _ := executeCommand(t, nil, "skill", "directory", action, "--help")
		if !strings.Contains(help, "Core 容器内的路径") || !strings.Contains(help, "skill install upload --dir ./my-skill --dry-run") {
			t.Fatalf("missing server/local Skill directory guidance: %s", help)
		}
		if action == "import" && !strings.Contains(help, `{"data":{"name":"my-skill"}}`) {
			t.Fatalf("missing Skill import metadata example: %s", help)
		}
	}
}

func TestOperationHelpExplainsAccessAndConfirmation(t *testing.T) {
	for _, tc := range []struct{ command, want, avoid string }{
		{"list", "不会扫描 Docker", "所有 LangBot 实例"},
		{"context check", "lbctl --context team capabilities", ""},
		{"stats", "operation.invoke", "--yes"},
		{"extension", "operation.invoke", "operation.stream"},
		{"extension list", "仅读取", "--yes"},
		{"op list", "operation.invoke", "operation.stream"},
		{"op stream", "operation.stream", ""},
		{"op call", "--yes", ""},
		{"workflow create", "--yes", "仅读取"},
		{"workspace list", "成员会话", "--api-key-stdin"},
		{"auth show-key", "--yes", ""},
		{"raw", "raw GET /api/v1/system/info", "--file"},
		{"api get", "/api/v1/system/tasks?type=user", ""},
		{"sysconfig", "写入配置值", ""},
		{"sysconfig get", "get api.port", "--yes"},
		{"task list", "--type user --kind plugin-operation", ""},
		{"logs", "每个容器", ""},
		{"monitoring errors", "Bot UUID", "session"},
		{"monitoring session", "单个 Bot UUID", "匹配任一"},
	} {
		code, out, _ := executeCommand(t, nil, append(strings.Fields(tc.command), "--help")...)
		if code != 0 || !strings.Contains(out, tc.want) || tc.avoid != "" && strings.Contains(out, tc.avoid) {
			t.Errorf("%s help: %s", tc.command, out)
		}
	}
}

func TestUnregisteredPathsSuggestLocalExamples(t *testing.T) {
	for _, tc := range []struct{ args, help string }{
		{"raw GET", "lbctl raw --help"},
		{"api get", "lbctl api get --help"},
	} {
		code, out, _ := executeCommand(t, nil, append(strings.Fields(tc.args), "/api/v1/never-echo-secret", "-o", "json")...)
		var response struct {
			Meta struct {
				Steps []struct{ Argv []string } `json:"next_steps"`
			}
		}
		if code != 8 || json.Unmarshal([]byte(out), &response) != nil || strings.Contains(out, "never-echo-secret") ||
			len(response.Meta.Steps) != 1 || strings.Join(response.Meta.Steps[0].Argv, " ") != tc.help {
			t.Errorf("%s: code=%d %s", tc.args, code, out)
		}
	}
}

func TestInputErrorsAreSpecificAndNeverEchoSuppliedValues(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"missing id", []string{"bot", "update"}, "缺少位置参数 <id>"},
		{"missing required flag", []string{"bot", "create"}, "缺少必需选项 --file"},
		{"missing flag value", []string{"bot", "create", "--file"}, "--file 需要提供值"},
		{"invalid numeric value", []string{"monitoring", "messages", "--limit", "never-echo-secret"}, "--limit 的值无效"},
		{"extra argument", []string{"bot", "update", "id", "never-echo-secret"}, "位置参数数量不正确"},
		{"unknown help", []string{"help", "never-echo-secret"}, "未知帮助主题"},
		{"misspelled action", []string{"bot", "deletee", "never-echo-secret"}, "lbctl bot delete?"},
		{"unknown nested action", []string{"plugin", "install", "never-echo-secret"}, "lbctl plugin install --help"},
		{"unknown flag", []string{"bot", "create", "--never-echo-secret"}, "未知选项或选项格式错误"},
	} {
		for _, format := range []string{"default", "json", "yaml"} {
			t.Run(test.name+"/"+format, func(t *testing.T) {
				args := append([]string{}, test.args...)
				if format != "default" {
					args = append([]string{"-o", format}, args...)
				}
				code, out, diagnostic := executeCommand(t, nil, args...)
				if code != 2 || diagnostic != "" || strings.Contains(out, "never-echo-secret") {
					t.Fatalf("unsafe or unclear error: code=%d stderr=%q output=%s", code, diagnostic, out)
				}
				if format == "default" {
					if !strings.Contains(out, "--help") || !strings.Contains(out, test.want) {
						t.Fatal("error omitted help hint")
					}
					return
				}
				var envelope map[string]any
				var err error
				if format == "json" {
					err = json.Unmarshal([]byte(out), &envelope)
				} else {
					err = yaml.Unmarshal([]byte(out), &envelope)
				}
				if err != nil || envelope["ok"] != false || envelope["error"].(map[string]any)["type"] != "input" || !strings.Contains(envelope["error"].(map[string]any)["message"].(string), test.want) {
					t.Fatalf("machine error contract changed: err=%v output=%s", err, out)
				}
			})
		}
	}
}

func TestFlagErrorUsesRequestedOutput(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		format string
	}{
		{[]string{"bot", "list", "--contxt", "never-echo-secret", "-o", "json"}, "json"},
		{[]string{"plugin", "install", "github", "qa/demo", "--banrch", "test", "--output=yaml"}, "yaml"},
		{[]string{"monitoring", "messages", "--limit", "never-echo-secret", "-ojson"}, "json"},
		{[]string{"bot", "list", "---malformed", "--output", "yaml"}, "yaml"},
		{[]string{"-o", "json", "bot", "list", "--unknown", "-o", "yaml"}, "yaml"},
		{[]string{"bot", "get", "--unknown", "--", "-o", "json"}, "human"},
		{[]string{"bot", "create", "--unknown", "--file", "--output=json"}, "human"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			code, out, diagnostic := executeCommand(t, nil, tc.args...)
			if code != 2 || diagnostic != "" || strings.Contains(out, "never-echo-secret") {
				t.Fatalf("code=%d stderr=%q output=%s", code, diagnostic, out)
			}
			if tc.format == "human" {
				if !strings.HasPrefix(out, "错误：") {
					t.Fatalf("expected human error: %s", out)
				}
				return
			}
			var envelope struct {
				OK    *bool
				Error struct{ Type string }
			}
			if err := yaml.Unmarshal([]byte(out), &envelope); err != nil || envelope.OK == nil || *envelope.OK || envelope.Error.Type != "input" || json.Valid([]byte(out)) != (tc.format == "json") {
				t.Fatalf("expected %s input error: %s", tc.format, out)
			}
		})
	}
}
