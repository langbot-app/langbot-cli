package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/result"
)

func TestSandboxVerificationRejectsDeploymentSourceForPrivateOverrides(t *testing.T) {
	settings := func(source string) map[string]any {
		e2b := map[string]any{"api_key_configured": true, "template": "same"}
		if source != "" {
			e2b["source"] = source
		}
		return map[string]any{"backend": "e2b", "e2b": e2b}
	}
	for _, before := range []string{"deployment", "workspace"} {
		for _, saved := range []string{"deployment", "workspace", ""} {
			for _, readback := range []string{"deployment", "workspace", ""} {
				for _, override := range []bool{false, true} {
					t.Run(fmt.Sprintf("before=%s/PUT=%s/GET=%s/override=%t", before, saved, readback, override), func(t *testing.T) {
						body := map[string]any{"backend": "e2b"}
						if override {
							body["e2b"] = map[string]any{"api_key": "private-key", "template": "same"}
						}
						expected, actual, _ := sandboxVerification(body, settings(before), settings(saved), settings(readback))
						value, err := verifyResourceWrite(WritePreflight{}, map[string]any{}, expected, actual)
						conflict := override && (saved == "deployment" || readback == "deployment")
						if (err != nil) != conflict || value.Data.(map[string]any)["verified"] != !override {
							t.Fatalf("expected=%v actual=%v value=%+v err=%v", expected, actual, value, err)
						}
						if conflict && result.AsError(err).Type != "verification_failed" {
							t.Fatalf("explicit source conflict lost: %v", err)
						}
					})
				}
			}
		}
	}
}

func TestSandboxVerificationUsesFirstSetupDefaultsWithoutWeakeningExplicitFields(t *testing.T) {
	settings := func(source, api, sandbox, template string) map[string]any {
		return map[string]any{"backend": "e2b", "e2b": map[string]any{"source": source, "api_url": api, "sandbox_url": sandbox, "template": template, "api_key_configured": true}}
	}
	blank := map[string]any{"api_url": "", "sandbox_url": "", "template": ""}
	empty := settings("deployment", "", "", "")
	custom := settings("deployment", "https://custom-api.test/", "https://custom-box.test/", "custom-template")
	resolved := settings("workspace", "https://resolved-api.test", "https://resolved-box.test", "resolved-template")
	customSaved := settings("workspace", "https://custom-api.test", "https://custom-box.test", "custom-template")
	for _, test := range []struct {
		name                           string
		draft, before, saved, readback map[string]any
		matches                        bool
		defaults                       int
	}{
		{"unknown deployment defaults", blank, empty, resolved, resolved, true, 3},
		{"custom deployment defaults", blank, custom, customSaved, customSaved, true, 3},
		{"custom deployment values replaced in both replies", blank, custom, resolved, resolved, false, 3},
		{"unresolved defaults without PUT fields", blank, empty, map[string]any{"e2b": map[string]any{}}, resolved, false, 3},
		{"unresolved default missing one PUT field", blank, empty, map[string]any{"e2b": map[string]any{"source": "workspace", "sandbox_url": "https://resolved-box.test", "template": "resolved-template"}}, resolved, false, 3},
		{"defaults changed after PUT", blank, empty, resolved, customSaved, false, 3},
		{"explicit first template trimmed", map[string]any{"template": "  selected  "}, empty, resolved, settings("workspace", "", "", "selected"), true, 0},
		{"explicit first template ignored by both replies", map[string]any{"template": "  selected  "}, empty, resolved, resolved, false, 0},
		{"explicit URL normalized", map[string]any{"api_url": "  https://selected.test///  "}, empty, resolved, settings("workspace", "https://selected.test", "", ""), true, 0},
		{"explicit URL ignored by both replies", map[string]any{"api_url": "https://selected.test"}, empty, resolved, resolved, false, 0},
		{"workspace empty template stays empty", map[string]any{"template": ""}, customSaved, customSaved, settings("workspace", "", "", ""), true, 0},
		{"workspace template spaces preserved", map[string]any{"template": "  selected  "}, customSaved, customSaved, settings("workspace", "", "", "  selected  "), true, 0},
		{"workspace template must not be trimmed", map[string]any{"template": "  selected  "}, customSaved, customSaved, settings("workspace", "", "", "selected"), false, 0},
		{"workspace empty URL is not a default request", map[string]any{"api_url": ""}, customSaved, resolved, resolved, false, 0},
		{"unknown source cannot select first setup defaults", blank, settings("", "", "", ""), resolved, resolved, false, 0},
		{"explicit field permits old PUT receipt", map[string]any{"template": "selected"}, empty, map[string]any{"e2b": map[string]any{}}, settings("workspace", "", "", "selected"), true, 0},
		{"known deployment values permit old PUT receipt", blank, custom, map[string]any{"e2b": map[string]any{}}, customSaved, true, 3},
		{"workspace override disappeared after PUT", blank, empty, resolved, settings("deployment", "https://resolved-api.test", "https://resolved-box.test", "resolved-template"), false, 3},
		{"unresolved defaults need workspace PUT evidence", blank, empty, settings("deployment", "https://resolved-api.test", "https://resolved-box.test", "resolved-template"), resolved, false, 3},
		{"missing prior values are not confirmed defaults", blank, map[string]any{"e2b": map[string]any{"source": "deployment"}}, resolved, resolved, false, 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := map[string]any{"backend": "e2b", "e2b": test.draft}
			expected, actual, defaulted := sandboxVerification(body, test.before, test.saved, test.readback)
			value, err := verifyResourceWrite(WritePreflight{}, map[string]any{}, expected, actual)
			if (err == nil) != test.matches || value.Data.(map[string]any)["verified"] != test.matches || len(defaulted) != test.defaults {
				t.Fatalf("expected=%v actual=%v defaulted=%v value=%+v err=%v", expected, actual, defaulted, value, err)
			}
			if len(defaulted) == 3 && strings.Join(defaulted, ",") != "e2b.api_url,e2b.sandbox_url,e2b.template" {
				t.Fatalf("unstable default evidence: %v", defaulted)
			}
		})
	}

	for _, configured := range []any{true, false, nil} {
		readback := settings("workspace", "", "", "selected")
		readback["e2b"].(map[string]any)["api_key_configured"] = configured
		expected, actual, _ := sandboxVerification(map[string]any{"backend": "e2b", "e2b": map[string]any{"template": "selected", "api_key": "private-key"}}, empty, resolved, readback)
		value, err := verifyResourceWrite(WritePreflight{}, map[string]any{}, expected, actual)
		data := value.Data.(map[string]any)
		if data["verified"] != false || (err == nil) != (configured == true) {
			t.Fatalf("hidden credential was verified: configured=%v value=%+v err=%v", configured, value, err)
		}
		if configured == true && !strings.Contains(strings.Join(data["verification"].(map[string]any)["unverified_fields"].([]string), ","), "e2b.api_key") {
			t.Fatalf("hidden credential limitation missing: %+v", value)
		}
	}
}

func TestResourceVerificationChecksSubmittedFields(t *testing.T) {
	route := func(policy map[string]any) map[string]any {
		return map[string]any{"event_bindings": []any{map[string]any{"policy": policy}}}
	}
	for _, test := range []struct {
		name              string
		expected, actual  map[string]any
		matches, verified bool
	}{
		{"unchanged name", map[string]any{"name": "new"}, map[string]any{"name": "old"}, false, false},
		{"default policy", map[string]any{"message_policy": map[string]any{"trigger": map[string]any{}}}, map[string]any{"message_policy": map[string]any{"trigger": map[string]any{"access-control": "default"}, "plugins": map[string]any{}}}, true, true},
		{"command defaults", map[string]any{"command_settings": map[string]any{"enabled": false}}, map[string]any{"command_settings": map[string]any{"enabled": false, "processors": []any{}}}, true, true},
		{"retained route selection", route(map[string]any{"trigger": map[string]any{}}), route(map[string]any{"trigger": map[string]any{}, "plugins": map[string]any{"enable_all": false}}), true, true},
		{"retained route switch", route(map[string]any{"plugins": map[string]any{"plugins": []any{}}}), route(map[string]any{"plugins": map[string]any{"plugins": []any{}, "enable_all": false}}), true, true},
		{"ignored route switch", route(map[string]any{"plugins": map[string]any{"enable_all": false}}), route(map[string]any{"plugins": map[string]any{"enable_all": true, "plugins": []any{}}}), false, false},
		{"missing false", map[string]any{"enable": false}, map[string]any{}, false, false},
		{"changed false", map[string]any{"enable": false}, map[string]any{"enable": true}, false, false},
		{"nested ignored", map[string]any{"config": map[string]any{"temperature": json.Number("0.5")}}, map[string]any{"config": map[string]any{"temperature": json.Number("0.7")}}, false, false},
		{"numeric representations and server defaults", map[string]any{"config": map[string]any{"limit": 2}}, map[string]any{"config": map[string]any{"limit": json.Number("2")}, "default": true}, true, true},
		{"ignored config clearing", map[string]any{"config": map[string]any{}}, map[string]any{"config": map[string]any{"old": true}}, false, false},
		{"masked credentials", map[string]any{"name": "new", "adapter_config": map[string]any{"token": "sensitive-value"}}, map[string]any{"name": "new", "adapter_config": map[string]any{"token": "***"}}, true, false},
		{"whole config masked", map[string]any{"config": map[string]any{"limit": 2}}, map[string]any{"config": "***"}, true, false},
		{"array changed", map[string]any{"stages": []any{"one", "two"}}, map[string]any{"stages": []any{"two", "one"}}, false, false},
		{"missing credential", map[string]any{"config": map[string]any{"token": "sensitive-value"}}, map[string]any{"config": map[string]any{}}, false, false},
		{"credential not saved", map[string]any{"config": map[string]any{"token": "sensitive-value"}}, map[string]any{"config": map[string]any{"token": ""}}, false, false},
		{"credential clearing observable", map[string]any{"config": map[string]any{"token": ""}}, map[string]any{"config": map[string]any{"token": ""}}, true, true},
		{"binding defaults", map[string]any{"event_bindings": []any{map[string]any{"target_uuid": "pipeline-a"}}}, map[string]any{"event_bindings": []any{map[string]any{"target_uuid": "pipeline-a", "id": "generated", "priority": 0}}}, true, true},
		{"submitted binding ID changed", map[string]any{"event_bindings": []any{map[string]any{"id": "expected"}}}, map[string]any{"event_bindings": []any{map[string]any{"id": "different", "priority": 0}}}, false, false},
		{"binding clearing ignored", map[string]any{"event_bindings": []any{}}, map[string]any{"event_bindings": []any{map[string]any{"id": "existing"}}}, false, false},
		{"binding order changed", map[string]any{"event_bindings": []any{map[string]any{"target_uuid": "a"}, map[string]any{"target_uuid": "b"}}}, map[string]any{"event_bindings": []any{map[string]any{"target_uuid": "b"}, map[string]any{"target_uuid": "a"}}}, false, false},
		{"binding filter clearing ignored", map[string]any{"event_bindings": []any{map[string]any{"filters": []any{}}}}, map[string]any{"event_bindings": []any{map[string]any{"id": "generated", "filters": []any{map[string]any{"field": "text"}}}}}, false, false},
		{"processor defaults", map[string]any{"plugin_processors": []any{map[string]any{"processor_uuid": "processor-a"}}}, map[string]any{"plugin_processors": []any{map[string]any{"processor_uuid": "processor-a", "enabled": true}}}, true, true},
		{"other records remain exact", map[string]any{"config": []any{map[string]any{"limit": 2}}}, map[string]any{"config": []any{map[string]any{"limit": 2, "extra": true}}}, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := verifyResourceWrite(WritePreflight{}, writeResultData("bot.update", "test"), test.expected, test.actual)
			data := got.Data.(map[string]any)
			if (err == nil) != test.matches || data["verified"] != test.verified {
				t.Fatalf("unexpected verification: %#v, %v", data, err)
			}
			if err != nil && (result.AsError(err).Type != "verification_failed" || strings.Contains(err.Error(), "sensitive-value")) {
				t.Fatalf("unsafe failure: %v", err)
			}
		})
	}
}
