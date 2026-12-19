package output

import (
	"bytes"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/i18n"
)

func TestGitHubRefsShowSelectionBeforeCompactBranchList(t *testing.T) {
	t.Setenv("COLUMNS", "40")
	sha := strings.Repeat("0123456789", 4)
	name := "feature/long-branch-name-that-must-remain-copyable"
	value := map[string]any{"ok": true, "data": map[string]any{
		"default_branch": "main", "requested_ref": name, "source_subdir": "plugins/qa", "truncated": true,
		"branches": []any{map[string]any{"name": name, "commit_sha": sha}}, "tags": []any{},
	}}
	var human, machine bytes.Buffer
	if err := RenderCommand(&human, value, FormatDefault, "plugin.github.refs"); err != nil {
		t.Fatal(err)
	}
	if err := RenderCommand(&machine, value, FormatJSON, "plugin.github.refs"); err != nil {
		t.Fatal(err)
	}
	out := human.String()
	row := sha[:12] + "  " + name
	if !strings.HasPrefix(out, "默认分支") || !strings.Contains(out, "plugins/qa") || !strings.Contains(out, "部分分支") || !strings.Contains(out, row) || strings.Contains(out, sha) || !strings.Contains(machine.String(), sha) {
		t.Fatalf("unexpected refs output: %s / %s", out, &machine)
	}
}

func TestArtifactCollectHumanOutputRetainsPartialDeliveryEvidence(t *testing.T) {
	var out bytes.Buffer
	value := map[string]any{"ok": false, "error": map[string]any{"message": "Artifact transfer failed"}, "data": map[string]any{
		"operation": "artifact.collect", "directory": "delivery",
		"summary": map[string]any{"saved": 1, "error": 1},
		"files": []any{
			map[string]any{"id": "art_complete", "file": "delivery/complete.bin", "status": "saved", "verified": true},
			map[string]any{"id": "art_denied", "file": "delivery/denied.bin", "status": "error", "stage": "download", "size": 5, "received_bytes": 2,
				"digest": "expected-sha", "received_sha256": "received-sha", "error": map[string]any{"http_status": 410, "server_code": "artifact_expired", "request_id": "request-evidence"}},
		},
	}}
	if err := RenderCommand(&out, value, FormatDefault, "artifact.collect"); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"art_complete", "complete.bin", "art_denied", "denied.bin", "download", "expected-sha", "received-sha", "410", "artifact_expired", "request-evidence"} {
		if !strings.Contains(out.String(), expected) {
			t.Fatalf("human output lost %q: %s", expected, out.String())
		}
	}
}

func TestKnowledgeReferencesShowsScopeRelationsAndNextPage(t *testing.T) {
	rows := []any{
		map[string]any{"kind": "workflow", "name": "Support", "uuid": "flow-id", "relation": "direct", "node_id": "node-a", "enabled": false},
		map[string]any{"kind": "bot", "name": "Chat Bot", "uuid": "bot-id", "relation": "bot_route", "route_id": "weekend", "target_kind": "workflow", "target_uuid": "flow-id", "enabled": true, "route_enabled": false},
		map[string]any{"kind": "pipeline", "name": "Old Chat", "uuid": "chat-id", "relation": "uncertain", "runner_id": "runner-id", "reason": "runner_unavailable"},
	}
	data := map[string]any{"scope": "saved_static_configuration", "kb_uuid": "kb-id", "total": 8, "rows": rows, "next_offset": 3}
	var out bytes.Buffer
	if err := RenderCommand(&out, map[string]any{"ok": true, "data": data}, FormatDefault, "knowledge-base.references"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"知识库 kb-id", "本页 3 条，共 8 条", "Support [flow-id]", "直接引用", "节点 node-a", "经路由 weekend 指向", "路由已停用", "无法判定（Runner 不可用）", "Runner runner-id", "--offset 3", "实际运行可能选择其他资源"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, out.String())
		}
	}
	delete(data, "next_offset")
	data["rows"] = []any{}
	out.Reset()
	if err := RenderCommand(&out, map[string]any{"ok": true, "data": data}, FormatDefault, "knowledge-base.references"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "本页 0 条，共 8 条") || strings.Contains(out.String(), "--offset") {
		t.Fatalf("empty final page: %s", out.String())
	}
}

func TestJournalIngestOutputShowsConfirmationPhases(t *testing.T) {
	var out bytes.Buffer
	value := map[string]any{"ok": false, "error": map[string]any{"type": "journal_unresolved", "message": "保留进度记录"}, "data": map[string]any{
		"batch": true, "operation": "knowledge_base.ingest", "journal": "progress.json",
		"summary": map[string]int{"total": 4, "completed": 1, "submitted": 0, "uploaded": 1, "planned": 1, "failed": 0, "unresolved": 1},
		"files": []map[string]any{
			{"path": "docs/a.txt", "phase": "completed", "document_uuid": "document-a", "task_id": "1", "artifact_id": "art_complete"},
			{"path": "docs/b.txt", "phase": "uploaded", "artifact_id": "art_uploaded"},
			{"path": "docs/c.txt", "phase": "planned"},
			{"path": "docs/d.txt", "phase": "store_intent", "problem": "submission_unresolved"},
		},
	}}
	if err := RenderCommand(&out, value, FormatDefault, "knowledge-base.ingest"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"progress.json", "已完成", "已上传", "待上传", "结果未知", "docs/a.txt", "docs/d.txt", "art_complete", "art_uploaded"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing journal phase %q: %s", want, out.String())
		}
	}
}

func TestBatchIngestOutputKeepsPartialResultsVisible(t *testing.T) {
	var out bytes.Buffer
	value := map[string]any{"ok": false, "error": map[string]any{"type": "batch_incomplete", "message": "批量入库未全部成功"}, "data": map[string]any{
		"batch": true, "operation": "knowledge_base.ingest", "dry_run": false,
		"summary": map[string]int{"total": 3, "completed": 1, "submitted": 0, "failed": 0, "unknown": 0, "pending": 1, "not_started": 1},
		"files": []map[string]any{
			{"path": "docs/a.txt", "status": "completed", "task_id": "17", "artifact_id": "art_complete"},
			{"path": "docs/b.txt", "status": "pending", "task_id": "18", "artifact_id": "art_pending", "error": map[string]any{"type": "wait_timeout", "message": "等待异步任务超时"}},
			{"path": "docs/c.txt", "status": "not_started"},
		},
	}}
	if err := RenderCommand(&out, value, FormatDefault, "knowledge-base.ingest"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"已完成 1", "等待未完成 1", "未开始 1", "docs/a.txt", "任务 17", "任务 18", "等待异步任务超时", "docs/c.txt", "art_complete", "art_pending"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q: %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "任务已完成") {
		t.Fatalf("batch failure reported as success: %s", out.String())
	}
	out.Reset()
	value["data"].(map[string]any)["dry_run"] = true
	if err := RenderCommand(&out, value, FormatDefault, "knowledge-base.ingest"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "批量预检未完成") || strings.Contains(out.String(), "预检通过") {
		t.Fatalf("incomplete dry-run reported as success: %s", out.String())
	}
}

func TestSingleIngestOutputDistinguishesConfirmedUploadIdentifiers(t *testing.T) {
	value := map[string]any{"ok": false, "error": map[string]any{"type": "task_failed", "message": "Indexing failed"}, "data": map[string]any{
		"operation": "knowledge_base.ingest", "step": "task_failed", "file_id": "upload-a", "artifact_id": "art_original", "task_id": "17", "submitted": true,
	}}
	for _, format := range []string{FormatDefault, FormatJSON, FormatYAML} {
		var out bytes.Buffer
		if err := RenderCommand(&out, value, format, "knowledge-base.ingest"); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"upload-a", "art_original", "17"} {
			if !strings.Contains(out.String(), id) {
				t.Fatalf("format=%v lost %s: %s", format, id, out.String())
			}
		}
		if format == FormatDefault && !strings.Contains(out.String(), "Artifact ID") {
			t.Fatalf("missing explicit Artifact label: %s", out.String())
		}
	}
}

func TestDefaultUninstallOutputIsConcise(t *testing.T) {
	var out bytes.Buffer
	value := map[string]any{
		"ok": true,
		"data": map[string]any{
			"action": "uninstall", "project_removed": true, "purge_data": false,
			"data_dir": "/secret/local/data", "record_preserved": true,
		},
	}
	if err := RenderCommand(&out, value, FormatDefault, "uninstall"); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "已卸载本机受管部署；数据和部署记录已保留" || strings.Contains(out.String(), "/secret/local/data") {
		t.Fatalf("unexpected uninstall output: %q", out.String())
	}
}

func TestUnloadedPluginListAndDetail(t *testing.T) {
	const stamp = "2026-12-01T01:02:03.456Z"
	plugin := map[string]any{"author": "Example", "name": "Idle", "enabled": true, "status": "tombstoned", "tombstone": map[string]any{"reason": "workspace_idle", "idle_days": 30, "tombstoned_at": stamp}}
	unknown := map[string]any{"name": "Other", "enabled": false, "status": "tombstoned"}
	var out bytes.Buffer
	if err := RenderCommand(&out, map[string]any{"ok": true, "data": map[string]any{"plugins": []any{plugin, unknown}}}, FormatDefault, "plugin.list"); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "已开启") || !strings.Contains(s, "已因闲置卸载") || !strings.Contains(s, "已关闭") || !strings.Contains(s, "已卸载") || strings.Contains(s, stamp) {
		t.Fatalf("list: %s", s)
	}
	envelope := map[string]any{"ok": true, "data": map[string]any{"plugin": plugin}}
	out.Reset()
	if err := RenderCommand(&out, envelope, FormatDefault, "plugin.get"); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "工作区闲置 30 天后已卸载 · "+stamp) || strings.Contains(s, "Tombstone") {
		t.Fatalf("detail: %s", s)
	}
	out.Reset()
	if err := RenderCommand(&out, envelope, FormatJSON, "plugin.get"); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, `"status": "tombstoned"`) || !strings.Contains(s, `"idle_days": 30`) || !strings.Contains(s, `"enabled": true`) {
		t.Fatalf("JSON: %s", s)
	}
}

func TestUninstallPurgeSummaryFollowsDataPurged(t *testing.T) {
	for _, test := range []struct {
		purged bool
		want   string
	}{
		{true, "已卸载本机受管部署并清理数据；备份和部署记录已保留"},
		{false, "已卸载本机受管部署，但数据清理未完成；请查看上方保留路径"},
	} {
		var out bytes.Buffer
		value := map[string]any{"ok": true, "data": map[string]any{
			"action": "uninstall", "project_removed": true, "purge_data": true, "data_purged": test.purged,
		}}
		if err := RenderCommand(&out, value, FormatDefault, "uninstall"); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(out.String()) != test.want {
			t.Fatalf("data_purged=%v: %q", test.purged, out.String())
		}
	}
}

func TestHumanActionNeverConfusesPreflightOrSubmissionWithCompletion(t *testing.T) {
	for _, test := range []struct {
		data         map[string]any
		ok           bool
		want, absent string
	}{
		{map[string]any{"dry_run": true}, true, "预检通过", "操作已完成"},
		{map[string]any{"dry_run": true}, false, "操作未完整确认", "预检通过"},
		{map[string]any{"submitted": true, "task_id": "42"}, true, "请求已提交", "操作已完成"},
		{map[string]any{"submitted": true, "step": "completed", "task_id": "42"}, true, "任务已完成", "请查看任务状态确认"},
		{map[string]any{"submitted": true, "step": "completed", "business_validation": "not_run"}, true, "任务已完成", "未执行"},
		{map[string]any{"dry_run": true, "business_validation": "server_preview"}, true, "服务端预览已完成", "未确认服务端业务校验"},
		{map[string]any{"verified": false, "verification": map[string]any{"observable_fields_match": true, "unverified_fields": []string{"token"}}}, true, "隐藏字段未验证", "回读验证通过"},
	} {
		var out bytes.Buffer
		value := map[string]any{"ok": test.ok, "data": test.data}
		if !test.ok {
			value["error"] = map[string]any{"type": "precondition", "message": "检查失败"}
		}
		if err := RenderCommand(&out, value, FormatDefault, "bot.update"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), test.want) || strings.Contains(out.String(), test.absent) {
			t.Fatalf("misleading outcome: %s", &out)
		}
	}
}

func TestLongHumanListsPreserveIDsAndMachineNames(t *testing.T) {
	t.Setenv("COLUMNS", "60")
	name := strings.Repeat("模型", 30)
	id := "12345678-1234-1234-1234-123456789012"
	value := map[string]any{"ok": true, "data": map[string]any{"models": []any{map[string]any{"name": name, "uuid": id, "provider_uuid": id}}}}
	var human, machine bytes.Buffer
	if err := RenderCommand(&human, value, FormatDefault, "model.list"); err != nil {
		t.Fatal(err)
	}
	if err := RenderCommand(&machine, value, FormatJSON, "model.list"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(human.String(), name) || !strings.Contains(human.String(), id) || !strings.Contains(machine.String(), name) {
		t.Fatalf("list lost identity or machine content: %s / %s", &human, &machine)
	}
}

func TestSkillPreviewShowsCoreChangesAndPublicationStatus(t *testing.T) {
	for _, tc := range []struct{ command, operation, lang, headline string }{
		{"skill.push", "skill.package.preview", i18n.English, "Core previewed the Skill package changes without publishing them."},
		{"skill.restore", "skill.restore", i18n.Chinese, "Core 已生成 Skill 变更预览，尚未发布。"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			defer i18n.Use(tc.lang)()
			var out bytes.Buffer
			err := renderDefault(&out, map[string]any{
				"ok": true,
				"data": map[string]any{
					"operation": tc.operation, "dry_run": true,
					"base_revision": "sha256:base", "proposed_revision": "sha256:proposed", "can_publish": false,
					"required_permissions": []any{"resource.view", "resource.manage"},
					"changes":              map[string]any{"added": []any{"new.bin"}, "modified": []any{"SKILL.md"}, "deleted": []any{"old.bin"}},
				},
			}, tc.command)
			if err != nil || !strings.HasPrefix(out.String(), tc.headline+"\n") {
				t.Fatalf("headline: %v %s", err, out.String())
			}
			for _, value := range []string{"sha256:base", "sha256:proposed", "resource.manage", "new.bin", "SKILL.md", "old.bin"} {
				if !strings.Contains(out.String(), value) {
					t.Fatalf("preview omitted %q: %s", value, out.String())
				}
			}
		})
	}
}

func TestSkillUpdatePreflightKeepsLimitedScope(t *testing.T) {
	defer i18n.Use(i18n.English)()
	got := actionSummary(map[string]any{"dry_run": true, "operation": "skill.update"})
	if !strings.HasPrefix(got, "Preflight passed;") || !strings.Contains(got, "server business validation not confirmed") {
		t.Fatalf("ordinary preflight: %q", got)
	}
}
