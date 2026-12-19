package requestbody

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/result"
)

func TestParseJSONObjectRejectsTrailingAndDuplicateKeys(t *testing.T) {
	for _, body := range []string{
		`{"name":"safe","name":"secret"}`,
		`{"name":"safe"} {"token":"secret"}`,
		`["not-an-object"]`,
	} {
		_, err := Parse("body.json", []byte(body))
		if result.AsError(err).Kind != "input" {
			t.Fatalf("Parse(%q) error = %+v, want input", body, result.AsError(err))
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("Parse(%q) exposed body content: %v", body, err)
		}
	}
}

func TestParseYAMLRejectsUnknownTagsDuplicateKeysAndNonStringKeys(t *testing.T) {
	for _, body := range []string{
		"name: safe\nname: secret\n",
		"!custom\nname: secret\n",
		"1: secret\n",
		"- secret\n",
	} {
		_, err := Parse("body.yaml", []byte(body))
		if result.AsError(err).Kind != "input" {
			t.Fatalf("Parse(%q) error = %+v, want input", body, result.AsError(err))
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("Parse(%q) exposed body content: %v", body, err)
		}
	}
}

func TestJSONRequestBodyEncoding(t *testing.T) {
	for _, name := range []string{"request.json", "-"} {
		_, err := Parse(name, []byte("{\"content\":\"\xd6\xd0\"}"))
		if err == nil || result.AsError(err).Kind != "input" || !strings.Contains(err.Error(), "UTF-8") {
			t.Fatalf("%s accepted malformed UTF-8: %v", name, err)
		}
		value, err := Parse(name, []byte(`{"content":"中文🙂�\uFFFD","count":9007199254740993}`))
		if err != nil || value["content"] != "中文🙂��" || value["count"] != json.Number("9007199254740993") {
			t.Fatalf("%s changed valid JSON: %#v (%v)", name, value, err)
		}
	}
	// YAML supports a UTF-16 BOM independently of JSON's UTF-8 requirement.
	value, err := Parse("request.yaml", []byte{0xff, 0xfe, 'a', 0, ':', 0, ' ', 0, 'b', 0})
	if err != nil || value["a"] != "b" {
		t.Fatalf("UTF-16 YAML = %#v (%v)", value, err)
	}
}

func TestParseYAMLObjectAndLoadStdin(t *testing.T) {
	value, err := Parse("body.yaml", []byte("name: bot\nenabled: true\nconfig:\n  retries: 2\n"))
	if err != nil || value["name"] != "bot" || value["enabled"] != true {
		t.Fatalf("Parse YAML = %#v, error = %v", value, err)
	}
	loaded, err := Load(context.Background(), "-", strings.NewReader("name: pipeline\n"))
	if err != nil || loaded["name"] != "pipeline" {
		t.Fatalf("Load stdin = %#v, error = %v", loaded, err)
	}
}

func TestValidateSourcesRejectsSharedStdin(t *testing.T) {
	if err := ValidateSources("-", true); result.AsError(err).Kind != "input" {
		t.Fatalf("shared stdin error = %+v, want input", result.AsError(err))
	}
	if err := ValidateSources("body.json", true); err != nil {
		t.Fatalf("file body with API key stdin failed: %v", err)
	}
}

func TestLoadRejectsOversizedInputAndHonorsCancellation(t *testing.T) {
	_, err := Load(context.Background(), "-", strings.NewReader(strings.Repeat("x", maxBytes+1)))
	if result.AsError(err).Kind != "input" || !strings.Contains(err.Error(), "过大") {
		t.Fatalf("oversized body error = %+v", result.AsError(err))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = Load(ctx, "-", strings.NewReader("name: delayed"))
	if result.AsError(err).Kind != "network" {
		t.Fatalf("cancelled body error = %+v", result.AsError(err))
	}
}
