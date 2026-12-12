package app

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/redact"
)

var pluginInteger = regexp.MustCompile(`^[+-]?\p{Nd}+(\.0+)?$`)
var pluginFloat = regexp.MustCompile(`^[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?$`)

// Python's decimal grammar accepts Unicode digits. Decimal digit sets are
// contiguous runs of 0..9, including adjacent mathematical digit sets.
func pluginDecimalDigit(r rune) rune {
	if r < 128 || !unicode.IsDigit(r) {
		return r
	}
	start := r
	for unicode.IsDigit(start - 1) {
		start--
	}
	return '0' + (r-start)%10
}

// Core coerces only top-level scalars declared by the plugin. Keep the original
// comparison for older servers, nested values and masked secrets.
func pluginConfigMatches(expected, actual map[string]any, types map[string]string) bool {
	if len(expected) != len(actual) {
		return false
	}
	for key, value := range expected {
		got, ok := actual[key]
		if !ok || !observableConfigEqual(value, got) && !pluginScalarMatches(types[key], value, got) {
			return false
		}
	}
	return true
}

func pluginScalarMatches(kind string, value, got any) bool {
	var text string
	switch v := value.(type) {
	case string:
		text = strings.TrimSpace(v)
		if kind == "bool" || kind == "boolean" {
			b, ok := got.(bool)
			return ok && strings.ToLower(text) == strconv.FormatBool(b)
		}
	case json.Number, int, int64, uint64, float64:
		text = fmt.Sprint(v)
	default:
		return false
	}
	n, ok := got.(json.Number)
	if !ok || len(text) > 10000 {
		return false
	}
	switch kind {
	case "int", "integer":
		if _, quoted := value.(string); !quoted && strings.ContainsAny(text, ".eE") {
			// JSON numbers such as 3e2 arrive at Core as floats. The same text
			// in a quoted integer field is intentionally not converted.
			f, err := strconv.ParseFloat(text, 64)
			if err == nil && f == 0 {
				return n == "0"
			}
			return err == nil && math.Trunc(f) == f && strconv.FormatFloat(f, 'f', 0, 64) == n.String()
		}
		if !pluginInteger.MatchString(text) {
			return false
		}
		// Compare integer digits exactly, including IDs beyond float64 precision.
		whole, _, _ := strings.Cut(text, ".")
		digits := strings.TrimLeft(strings.Map(pluginDecimalDigit, whole), "+-0")
		if digits == "" {
			return n == "0"
		}
		if text[0] == '-' {
			digits = "-" + digits
		}
		return digits == n.String()
	case "float", "number":
		text = strings.Map(pluginDecimalDigit, text)
		if !pluginFloat.MatchString(text) {
			return false
		}
		want, err := strconv.ParseFloat(text, 64)
		actual, readErr := n.Float64()
		if !strings.ContainsAny(n.String(), ".eE") && strconv.FormatFloat(actual, 'f', 0, 64) != n.String() {
			return false
		}
		return err == nil && readErr == nil && actual == want
	}
	return false
}

// verifyResourceWrite compares submitted fields, not just resource existence.
// Redacted values cannot prove persistence; expose that limit explicitly.
func verifyResourceWrite(preflight WritePreflight, data, expected, actual map[string]any) (Result, error) {
	checked, hidden := []string{}, []string{}
	matched := verifyResourceValue(expected, actual, "", &checked, &hidden)
	sort.Strings(checked)
	sort.Strings(hidden)
	data["verified"] = matched && len(hidden) == 0
	data["verification"] = map[string]any{
		"scope": "submitted_fields", "observable_fields_match": matched,
		"checked_fields": checked, "unverified_fields": hidden,
	}
	finished := Result{Data: data, Meta: preflight.Meta()}
	if !matched {
		return finished, verificationError(i18n.T("Write succeeded but submitted fields differ on readback; the resource may have changed, inspect before proceeding"))
	}
	return finished, nil
}

func verifyResourceValue(expected, actual any, path string, checked, hidden *[]string) bool {
	// A server-side whole-value mask is also unobservable, regardless of field name.
	if text, ok := actual.(string); ok && (text == "***" || text == redact.Mask) {
		*hidden = append(*hidden, path)
		return true
	}
	switch value := expected.(type) {
	case map[string]any:
		got, ok := actual.(map[string]any)
		// Core adds IDs and defaults to binding records. Nested configuration
		// objects still use exact replacement semantics.
		binding := (strings.HasPrefix(path, "event_bindings[") || strings.HasPrefix(path, "plugin_processors[")) && strings.IndexByte(path, ']') == len(path)-1
		_, routeField, _ := strings.Cut(path, "].")
		routePolicy := strings.HasPrefix(path, "event_bindings[") && (routeField == "policy" || strings.HasPrefix(routeField, "policy."))
		defaulted := routePolicy || path == "message_policy" || strings.HasPrefix(path, "message_policy.") || path == "command_settings" || strings.HasPrefix(path, "command_settings.builtin.")
		if !ok || (path != "" && !binding && !defaulted && len(value) != len(got)) {
			return false
		}
		matched := true
		for key, item := range value {
			child := key
			if path != "" {
				child = path + "." + key
			}
			actualItem, exists := got[key]
			if !exists {
				if binding && key == "policy" && item == nil {
					*checked = append(*checked, child)
					continue
				}
				matched = false
				continue
			}
			if redact.IsSecretField(key) {
				if actualItem == nil || actualItem == "" {
					*checked = append(*checked, child)
					if !observableConfigEqual(item, actualItem) {
						matched = false
					}
					continue
				}
				*hidden = append(*hidden, child)
				continue
			}
			if !verifyResourceValue(item, actualItem, child, checked, hidden) {
				matched = false
			}
		}
		if len(value) == 0 {
			*checked = append(*checked, path)
		}
		return matched
	case []any:
		got, ok := actual.([]any)
		if !ok || len(value) != len(got) {
			return false
		}
		matched := true
		for i, item := range value {
			if !verifyResourceValue(item, got[i], fmt.Sprintf("%s[%d]", path, i), checked, hidden) {
				matched = false
			}
		}
		if len(value) == 0 {
			*checked = append(*checked, path)
		}
		return matched
	default:
		// URL masking and connection-key replacement use the same visible projection.
		// Do not compare credential text or include values in diagnostics.
		field := path
		for i := len(field) - 1; i >= 0; i-- {
			if field[i] == '.' {
				field = field[i+1:]
				break
			}
		}
		visible := redact.Configuration(expected, field)
		if !observableConfigEqual(visible, expected) {
			*hidden = append(*hidden, path)
		}
		*checked = append(*checked, path)
		return observableConfigEqual(visible, actual)
	}
}
