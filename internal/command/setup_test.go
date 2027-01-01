package command

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestSetupFlagsAndSchema(t *testing.T) {
	if r := executeSchemaForTest(t, "schema", "--command", "setup"); r.code != 0 {
		t.Fatal(r)
	}
	for _, args := range [][]string{
		{"setup"}, {"setup", "--endpoint", "http://example.invalid"},
		{"setup", "--endpoint", "https://core.example", "--as-member"},
		{"setup", "--endpoint", "https://core.example", "--api-key-stdin"},
		{"setup", "--endpoint", "https://core.example", "--context", "private"},
	} {
		var out bytes.Buffer
		code := Execute(t.Context(), args, Dependencies{In: &panicReader{}, Out: &out, Err: io.Discard, Transport: panicRoundTripper{}})
		if code == 0 {
			t.Fatalf("accepted %q", args)
		}
	}
	var out bytes.Buffer
	code := Execute(t.Context(), []string{"setup", "--help"}, Dependencies{Out: &out, Err: io.Discard})
	for _, f := range []string{"--endpoint", "--no-browser", "--foreground", "--profile"} {
		if code != 0 || !strings.Contains(out.String(), f) || strings.Contains(out.String(), "--api-key-stdin") {
			t.Fatalf("bad setup help %s", &out)
		}
	}
}
