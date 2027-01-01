package edge

import (
	"context"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/langbot-app/langbot-cli/internal/harness"
)

var probeID = regexp.MustCompile("^[0-9a-f]{32}$")

type optionsResult struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Options   harness.Options `json:"options"`
	Error     string          `json:"error,omitempty"`
}

func unavailable(requestID string) optionsResult {
	return optionsResult{Type: "runtime.options.result", RequestID: requestID, Error: "unavailable"}
}

// Only probe approved built-ins, in a separate working directory without
// a run token, conversation history, MCP servers or input files.
func (r Runtime) options(ctx context.Context, f frame) optionsResult {
	reply := unavailable(f.RequestID)
	spec := f.Harness
	if !slices.Contains(r.Policy.ids(), spec.ID) || (r.AllowStart != nil && !r.AllowStart(spec.ID)) ||
		(f.Provider != "" && (!idPattern.MatchString(f.Provider) || len(f.Provider) > 64)) || len(f.Model) > 160 {
		return reply
	}
	if !slices.ContainsFunc(harness.Builtins(), func(s harness.Spec) bool {
		return spec.ID == s.ID && spec.Protocol == s.Protocol && spec.Command == s.Command && slices.Equal(spec.Args, s.Args)
	}) || harness.Validate(r.Policy.Policy, spec, r.Policy.Root) != nil {
		return reply
	}
	dir, err := os.MkdirTemp(r.Policy.Root, ".lbctl-options-")
	if err != nil {
		return reply
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	opts, err := harness.Discover(ctx, harness.Config{
		Spec: spec, Policy: r.Policy.Policy, Dir: dir, Selection: harness.Selection{Provider: f.Provider, Model: f.Model},
	})
	if r.AllowStart != nil && !r.AllowStart(spec.ID) {
		return reply
	}
	if err == nil {
		reply.Options = opts
		reply.Error = ""
	} else {
		// Local providers can be listed before the default provider authenticates.
		// Never forward adapter diagnostics or settings to Core.
		reply.Options.Providers = opts.Providers
	}
	return reply
}
