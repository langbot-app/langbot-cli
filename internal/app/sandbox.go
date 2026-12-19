package app

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

// SandboxConfig delegates backend lifecycle and credential retention to Core.
func (s *Service) SandboxConfig(ctx context.Context, action string, body map[string]any, refresh, dryRun, confirmed bool, options CheckOptions) (Result, error) {
	operation := "workspace.sandbox." + action
	if action == "get" {
		preflight, err := s.readPreflight(ctx, operation, "workspace.view", options)
		if err != nil {
			return Result{Meta: preflight.Meta()}, err
		}
		client, target := s.writeClient(preflight)
		settings, err := client.WorkspaceSandbox(ctx, target, action, refresh, nil)
		return Result{Data: settings, Meta: preflight.Meta()}, err
	}
	if action != "update" && action != "reset" && action != "check" && action != "test" {
		return Result{}, result.New("input", i18n.T("Unknown sandbox configuration operation"))
	}
	if err := validateSandboxBody(action, body); err != nil {
		return Result{}, err
	}
	if !dryRun && !confirmed && action != "check" {
		message := i18n.T("Saving workspace sandbox settings requires --yes; only new tasks are affected, existing tasks retain their snapshots")
		if action == "test" {
			message = i18n.T("Test creates, executes and deletes a temporary E2B sandbox, consuming quota and potentially incurring charges; explicitly pass --yes")
		}
		if action == "reset" {
			message = i18n.T("Resetting workspace sandbox configuration clears backend, E2B credentials and resource limit overrides and requires --yes")
		}
		return Result{}, result.New("input", message)
	}
	preflight, err := s.writePreflight(ctx, operation, "workspace.update", options)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	client, target := s.writeClient(preflight)
	var previous map[string]any
	if action == "update" {
		settings, getErr := client.WorkspaceSandbox(ctx, target, "get", true, body)
		if getErr != nil {
			return Result{Meta: preflight.Meta()}, getErr
		}
		if body["e2b_source"] == "platform" && !platformSandboxReady(settings) {
			return Result{Data: map[string]any{"settings": settings}, Meta: preflight.Meta()}, result.New("precondition", i18n.T("Core has not confirmed an available platform sandbox"))
		}
		if err := validateSandboxLimits(body, settings); err != nil {
			return Result{Data: map[string]any{"settings": settings}, Meta: preflight.Meta()}, err
		}
		previous = settings
	}
	if dryRun {
		return writePlan(preflight, operation, ""), nil
	}
	data := map[string]any{"operation": operation, "server_write": false, "saved": false}
	settings, err := client.WorkspaceSandbox(ctx, target, action, false, body)
	if err != nil {
		if result.AsError(err).Type == "result_unknown" {
			data["server_write"] = "unknown"
			if action == "update" || action == "reset" {
				data["saved"] = "unknown"
			} else if action == "test" {
				data["executed"] = "unknown"
			}
		}
		return Result{Data: data, Meta: preflight.Meta()}, err
	}
	if action == "reset" {
		data["reset"] = true
	} else {
		data["settings"] = settings
	}
	if action == "update" || action == "reset" {
		data["server_write"], data["saved"] = true, true
		readback, readErr := client.WorkspaceSandbox(ctx, target, "get", false, body)
		if readErr != nil {
			return Result{Data: data, Meta: preflight.Meta()}, readbackError(readErr)
		}
		data["settings"] = readback
		expected, actual, defaulted := sandboxVerification(body, previous, settings, readback)
		if action == "reset" {
			e2b, _ := readback["e2b"].(map[string]any)
			expected = map[string]any{"backend": nil, "limits": map[string]any{}, "e2b_source": "deployment"}
			actual = map[string]any{"backend": readback["backend"], "limits": readback["limits"], "e2b_source": e2b["source"]}
		}
		value, verifyErr := verifyResourceWrite(preflight, data, expected, actual)
		if len(defaulted) > 0 {
			data["verification"].(map[string]any)["defaulted_fields"] = defaulted
		}
		return value, verifyErr
	}
	if action == "test" {
		data["executed"] = "unknown"
	}
	if source, ok := body["e2b_source"].(string); ok && sandboxE2BSource(settings) != source {
		return Result{Data: data, Meta: preflight.Meta()}, result.New("precondition", i18n.T("Core did not confirm the requested E2B source"))
	}
	for _, value := range settings["backends"].([]any) {
		backend, ok := value.(map[string]any)
		if !ok || backend["name"] != "e2b" {
			continue
		}
		cleaned := backend["cleanup_reason"] == nil || backend["cleanup_reason"] == ""
		if action == "test" && body["e2b"] == nil && sandboxE2BSource(settings) == "platform" &&
			backend["available"] == true && backend["template_validated"] == false && cleaned {
			data["executed"] = false
			return Result{Data: data, Meta: preflight.Meta()}, result.New("precondition", i18n.T("Platform sandboxes support connectivity checks only. No temporary sandbox ran. Use lbctl sandbox config check"))
		}
		if backend["available"] == true && (action != "test" || backend["template_validated"] == true && backend["template_validation"] == "ready" && cleaned) {
			if action == "test" {
				data["executed"] = true
			}
			return Result{Data: data, Meta: preflight.Meta()}, nil
		}
		failure := result.New("precondition", i18n.T("E2B connection check failed; see backend diagnostics"))
		if action == "test" {
			failure = result.New("server", i18n.T("E2B execution or cleanup was not confirmed; inspect template_validation, reason and cleanup_reason"))
			if backend["template_validation"] == "unsupported" {
				failure = result.New("incompatible", i18n.T("Core or Box SDK/Runtime has not confirmed temporary E2B test support; see backend diagnostics"))
			}
		}
		failure.Type = "sandbox_" + action + "_failed"
		return Result{Data: data, Meta: preflight.Meta()}, failure
	}
	return Result{Data: data, Meta: preflight.Meta()}, result.New("incompatible", i18n.T("Server did not return E2B backend diagnostics; check Core, Box SDK and Runtime support"))
}

func platformSandboxReady(settings map[string]any) bool {
	platform, _ := settings["platform_sandbox"].(map[string]any)
	return platform["ready"] == true
}

// Core reports both static and managed credentials as deployment. Retained
// workspace URLs and api_key_configured do not identify the active source.
func sandboxE2BSource(settings map[string]any) string {
	e2b, _ := settings["e2b"].(map[string]any)
	if e2b["source"] == "workspace" {
		return "workspace"
	}
	if e2b["source"] == "deployment" && platformSandboxReady(settings) {
		return "platform"
	}
	return ""
}

func validateSandboxBody(action string, body map[string]any) error {
	if action == "reset" {
		return validateBodyFields(body)
	}
	fields := []string{"e2b", "e2b_source"}
	if action == "update" {
		fields = append(fields, "backend", "limits")
		backend, _ := body["backend"].(string)
		if backend != "docker" && backend != "e2b" && backend != "nsjail" {
			return result.New("input", i18n.T("backend must be docker, e2b or nsjail"))
		}
	}
	if err := validateBodyFields(body, fields...); err != nil {
		return err
	}
	if source, supplied := body["e2b_source"]; supplied {
		if source != "workspace" && source != "platform" || action == "update" && body["backend"] != "e2b" {
			return result.New("input", i18n.T("e2b_source must be platform or workspace and requires the e2b backend"))
		}
		if source == "platform" && body["e2b"] != nil {
			return result.New("input", i18n.T("Omit e2b and --e2b-api-key-env when selecting the platform sandbox"))
		}
		if source == "platform" && action == "test" {
			return result.New("input", i18n.T("Platform sandboxes support connectivity checks only. No temporary sandbox ran. Use lbctl sandbox config check"))
		}
	}
	if raw := body["e2b"]; raw != nil {
		e2b, ok := raw.(map[string]any)
		if !ok {
			return result.New("input", i18n.T("e2b must be an object"))
		}
		if err := validateBodyFields(e2b, "api_url", "sandbox_url", "api_key", "template"); err != nil {
			return err
		}
		for _, value := range e2b {
			if _, ok := value.(string); !ok {
				return result.New("input", i18n.T("E2B configuration fields must be strings"))
			}
		}
	}
	// A draft without a key can inherit a static deployment key, even when
	// Core labels its response workspace. A test could bill that account.
	if body["e2b_source"] == "workspace" && (action == "test" || body["e2b"] != nil) {
		draft, _ := body["e2b"].(map[string]any)
		key, _ := draft["api_key"].(string)
		if strings.TrimSpace(key) == "" {
			return result.New("input", i18n.T("For an explicit workspace test or draft, provide a key with --e2b-api-key-env to prevent fallback to deployment credentials"))
		}
	}
	if raw := body["limits"]; raw != nil {
		limits, ok := raw.(map[string]any)
		if !ok {
			return result.New("input", i18n.T("limits must be an object"))
		}
		if err := validateBodyFields(limits, "timeout_sec", "idle_ttl_sec", "max_sessions", "cpus", "memory_mb", "pids_limit", "workspace_quota_mb"); err != nil {
			return err
		}
		for name, value := range limits {
			if value == nil {
				continue
			}
			n, ok := sandboxNumber(value)
			if !ok || n <= 0 || name != "cpus" && math.Trunc(n) != n {
				return result.New("input", i18n.T("limits must be positive; only cpus accepts fractions"))
			}
		}
	}
	return nil
}

func sandboxNumber(value any) (float64, bool) {
	if value == nil {
		return 0, false
	}
	encoded, err := json.Marshal(value)
	var n float64
	if err != nil || json.Unmarshal(encoded, &n) != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

func validateSandboxLimits(body, settings map[string]any) error {
	limits, _ := body["limits"].(map[string]any)
	caps, _ := settings["limit_caps"].(map[string]any)
	var capabilities map[string]any
	backends, _ := settings["backends"].([]any)
	for _, raw := range backends {
		if backend, ok := raw.(map[string]any); ok && backend["name"] == body["backend"] {
			capabilities, _ = backend["limit_capabilities"].(map[string]any)
		}
	}
	for name, value := range limits {
		if value == nil {
			continue
		}
		if capabilities[name] != true {
			return result.New("precondition", name+i18n.T(" is not supported by the selected backend or platform policy"))
		}
		rawCap, configured := caps[name]
		if !configured {
			continue
		}
		cap, ok := sandboxNumber(rawCap)
		if !ok {
			return result.New("incompatible", i18n.T("Server did not return ")+name+i18n.T(" effective limit"))
		}
		n, _ := sandboxNumber(value)
		if n > cap {
			return result.New("input", name+i18n.T(" exceeds the server limit"))
		}
	}
	return nil
}

func sandboxVerification(body, previous, saved, readback map[string]any) (map[string]any, map[string]any, []string) {
	expected := map[string]any{"backend": body["backend"]}
	actual := map[string]any{"backend": readback["backend"]}
	var defaulted []string
	if limits, ok := body["limits"].(map[string]any); ok {
		values := map[string]any{}
		for key, value := range limits {
			if value != nil {
				values[key] = value
			}
		}
		expected["limits"], actual["limits"] = values, readback["limits"]
	}
	requested, explicit := body["e2b_source"].(string)
	if explicit {
		expected["e2b_source"], actual["e2b_source"] = requested, sandboxE2BSource(readback)
		if source := sandboxE2BSource(saved); source != requested {
			actual["e2b_source"] = source
		}
	}
	if e2b, ok := body["e2b"].(map[string]any); ok {
		want, got := map[string]any{}, map[string]any{}
		before, _ := previous["e2b"].(map[string]any)
		acknowledged, _ := saved["e2b"].(map[string]any)
		public, _ := readback["e2b"].(map[string]any)
		retained := previous["platform_sandbox"] != nil && before["api_key_configured"] == true
		first := before["source"] == "deployment" && !retained
		// An E2B draft writes a private override. Either response explicitly
		// selecting deployment credentials contradicts that write, even when
		// the public values match. Older responses may omit source entirely.
		source := public["source"]
		if acknowledged["source"] == "deployment" {
			source = "deployment"
		}
		if !explicit && (source == "deployment" || source == "workspace") {
			expected["e2b_source"], actual["e2b_source"] = "workspace", source
		}
		for key, value := range e2b {
			if key == "api_key" {
				if value == "" {
					continue
				}
				want[key] = value
				if public["api_key_configured"] == true {
					got[key] = "***"
				}
				continue
			}
			text := value.(string)
			if first {
				if strings.TrimSpace(text) == "" {
					defaulted = append(defaulted, "e2b."+key)
					// Blank first-time fields inherit deployment values. When the
					// public snapshot has no value, only the PUT's resolved value
					// can establish an expectation for the independent GET.
					var known bool
					text, known = before[key].(string)
					if !known {
						want[key] = value
						continue
					}
					if strings.TrimSpace(text) == "" || text == "***" {
						text, _ = acknowledged[key].(string)
						if acknowledged["source"] != "workspace" || strings.TrimSpace(text) == "" || text == "***" {
							want[key] = value
							continue
						}
					}
				} else if key == "template" {
					text = strings.TrimSpace(text)
				}
			}
			if existing, exists := public[key]; exists {
				got[key] = existing
			}
			want[key] = text
			if key == "api_url" || key == "sandbox_url" {
				want[key] = strings.TrimRight(strings.TrimSpace(text), "/")
				if text, ok := got[key].(string); ok {
					got[key] = strings.TrimRight(strings.TrimSpace(text), "/")
				}
			}
		}
		expected["e2b"], actual["e2b"] = want, got
	}
	sort.Strings(defaulted)
	return expected, actual, defaulted
}
