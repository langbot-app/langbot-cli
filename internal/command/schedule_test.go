package command

import "testing"

func TestScheduleBodyBuildsCronAgentAction(t *testing.T) {
	body, err := scheduleBody("", "0 9 * * 1-5", "", "", "Asia/Shanghai", "", "Morning", "", "", "", "agent-1", "hello", "", "", "", "")
	if err != nil {
		t.Fatalf("scheduleBody() error = %v", err)
	}
	if body["schedule_type"] != "cron" || body["cron_expression"] != "0 9 * * 1-5" || body["action_type"] != "agent" {
		t.Fatalf("scheduleBody() = %#v", body)
	}
	action, ok := body["action_spec"].(map[string]any)
	if !ok || action["agent_uuid"] != "agent-1" || action["prompt_template"] != "hello" {
		t.Fatalf("agent action = %#v", body["action_spec"])
	}
}

func TestScheduleBodyRejectsInvalidInterval(t *testing.T) {
	if _, err := scheduleBody("", "", "zero", "", "", "", "", "", "", "", "", "", "", "", "", ""); err == nil {
		t.Fatal("scheduleBody() accepted an invalid interval")
	}
}
