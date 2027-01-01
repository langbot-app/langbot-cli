// Package harness launches locally authorized coding agents over stdio.
// A remote declaration never chooses a binary path, a directory, or a trust key.
package harness

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"
)

type Signature struct {
	KeyID string `json:"key_id"`
	Value string `json:"value"`
}

type Spec struct {
	ID        string     `json:"id"`
	Protocol  string     `json:"protocol"`
	Command   string     `json:"command"`
	Args      []string   `json:"args"`
	Signature *Signature `json:"signature,omitempty"`
}

// Policy is supplied exclusively by the machine owner.
type Policy struct {
	Root        string            `json:"root"`
	Executables map[string]string `json:"executables"`
	Trusted     map[string]string `json:"trusted"`
	PublicKeys  map[string]string `json:"public_keys"`
	SessionDir  string            `json:"session_dir"`
	AgentHome   string            `json:"agent_home,omitempty"`
	LocalMCP    []map[string]any  `json:"local_mcp,omitempty"`
}

type Steer struct{ Text, DeliveryID string }

type Config struct {
	Spec       Spec
	Policy     Policy
	Dir        string
	SessionKey string
	Selection  Selection
	Prompt     string
	MCPServers []map[string]any
	Env        map[string]string
	Steer      <-chan Steer
	Emit       func(kind string, data map[string]any) error
	// Permission returns one of the original option IDs, or "" to cancel.
	Permission func(context.Context, map[string]any) (string, error)
}

// Builtins are launch descriptions, not implicit grants.
func Builtins() []Spec {
	return []Spec{
		{ID: "codex", Protocol: "acp-v1", Command: "codex-acp", Args: []string{}},
		{ID: "claude-code", Protocol: "acp-v1", Command: "claude-agent-acp", Args: []string{}},
		{ID: "opencode", Protocol: "acp-v1", Command: "opencode", Args: []string{"acp"}},
		{ID: "gemini", Protocol: "acp-v1", Command: "gemini", Args: []string{"--acp"}},
		{ID: "kimi", Protocol: "acp-v1", Command: "kimi", Args: []string{"acp"}},
		{ID: "antigravity", Protocol: "acp-v1", Command: "agy", Args: []string{"acp"}},
	}
}

var identifier = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$")

func shell(name string) bool {
	name = strings.ToLower(filepath.Base(name))
	switch filepath.Ext(name) {
	case ".bat", ".cmd", ".ps1":
		return true
	}
	switch strings.TrimSuffix(name, ".exe") {
	case "sh", "bash", "fish", "dash", "zsh", "ksh", "csh", "tcsh", "cmd", "powershell", "pwsh", "env", "busybox":
		return true
	}
	return false
}

// Canonical returns the signed UTF-8 JSON object, without a signature or newline.
func Canonical(spec Spec) ([]byte, error) {
	if !identifier.MatchString(spec.ID) || !identifier.MatchString(spec.Command) || shell(spec.Command) ||
		(spec.Protocol != "acp-v1" && spec.Protocol != "line-v1") || spec.Args == nil || len(spec.Args) > 32 {
		return nil, errors.New("invalid harness specification")
	}
	for _, arg := range spec.Args {
		if len(arg) > 4096 || !utf8.ValidString(arg) || strings.ContainsAny(arg, "\x00\r\n\u2028\u2029") {
			return nil, errors.New("invalid harness argument")
		}
	}
	spec.Signature = nil
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(spec); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

func Digest(spec Spec) (string, error) {
	body, err := Canonical(spec)
	if err != nil {
		return "", err
	}
	return digest(body), nil
}

func digest(body []byte) string {
	d := sha256.Sum256(body)
	return hex.EncodeToString(d[:])
}

func authorize(p Policy, s Spec) error {
	body, err := Canonical(s)
	if err != nil {
		return err
	}
	if sig := s.Signature; sig != nil {
		pub, e1 := base64.StdEncoding.Strict().DecodeString(p.PublicKeys[sig.KeyID])
		sign, e2 := base64.StdEncoding.Strict().DecodeString(sig.Value)
		if sig.KeyID == "" || e1 != nil || e2 != nil || len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, body, sign) {
			return errors.New("untrusted harness signature")
		}
	} else if p.Trusted[s.ID] != digest(body) {
		return errors.New("local approval required for this exact harness specification")
	}
	return nil
}

func resolveDir(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("expected an absolute local directory")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", errors.New("cannot resolve local harness directory")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", errors.New("invalid local harness directory")
	}
	return resolved, nil
}

func resolve(p Policy, s Spec, dir string) (string, string, error) {
	if err := authorize(p, s); err != nil {
		return "", "", err
	}
	path := p.Executables[s.Command]
	if !filepath.IsAbs(path) || shell(path) {
		return "", "", errors.New("harness command has no authorized local executable")
	}
	executable, err := filepath.EvalSymlinks(path)
	if err != nil || shell(executable) {
		return "", "", errors.New("invalid local harness executable")
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode()&0111 == 0) {
		return "", "", errors.New("harness executable unavailable")
	}
	root, err := resolveDir(p.Root)
	if err != nil {
		return "", "", err
	}
	cwd, err := resolveDir(dir)
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(root, cwd)
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return "", "", errors.New("outside authorized harness root")
	}
	return executable, cwd, nil
}

func Validate(p Policy, s Spec, dir string) error {
	_, _, err := resolve(p, s, dir)
	return err
}
