package edge

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/langbot-app/langbot-cli/internal/harness"
	"github.com/langbot-app/langbot-cli/internal/result"
)

// Harnesses advertises additional signed manifests. Advertising a name never
// grants permission to execute it. Validate still checks the exact run spec.
type Policy struct {
	harness.Policy
	Harnesses []string `json:"harnesses,omitempty"`
}

func loadJSON(path string, into any) error {
	bad := result.New("input", "Expected a local JSON file with known keys and at most 1 MiB")
	file, err := os.Open(path)
	if err != nil {
		return bad
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err != nil || len(data) > 1<<20 || !json.Valid(data) || dec.Decode(into) != nil {
		return bad
	}
	return nil
}

func LoadPolicy(path string) (Policy, error) {
	var p Policy
	if err := loadJSON(path, &p); err != nil {
		return p, err
	}
	if !filepath.IsAbs(p.Root) || len(p.Executables) == 0 {
		return p, result.New("input", "Runtime policy requires an absolute root and local executables")
	}
	if p.SessionDir == "" {
		file, err := filepath.Abs(path)
		if err != nil {
			return p, err
		}
		p.SessionDir = filepath.Join(filepath.Dir(file), ".lbctl-sessions")
	}
	return p, nil
}

func (p Policy) ids() []string {
	ids := slices.Clone(p.Harnesses)
	for id := range p.Trusted {
		ids = append(ids, id)
	}
	if len(p.PublicKeys) > 0 {
		for _, spec := range harness.Builtins() {
			if p.Executables[spec.Command] != "" {
				ids = append(ids, spec.ID)
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func Trust(path, id, specFile string, yes bool) (any, error) {
	p, err := LoadPolicy(path)
	if err != nil {
		return nil, err
	}
	var spec harness.Spec
	if specFile == "" {
		for _, builtin := range harness.Builtins() {
			if builtin.ID == id {
				spec = builtin
				break
			}
		}
	} else if err = loadJSON(specFile, &spec); err != nil {
		return nil, err
	}
	digest, err := harness.Digest(spec)
	if err != nil || spec.ID != id {
		return nil, result.New("input", "Supply a matching local --spec or a built-in harness ID")
	}
	if spec.Signature == nil {
		if p.Trusted == nil {
			p.Trusted = map[string]string{}
		}
		p.Trusted[id] = digest
	} else {
		// Opting into a publisher must not also approve unsigned copies.
		// Validate the signature below before replacing any persisted pin.
		delete(p.Trusted, id)
		if !slices.Contains(p.ids(), id) {
			p.Harnesses = append(p.Harnesses, id)
		}
	}
	if err = harness.Validate(p.Policy, spec, p.Root); err != nil {
		return nil, result.New("permission", "Check the policy root, executable and harness signature")
	}
	report := map[string]any{"harness": spec, "digest": digest, "executable": p.Executables[spec.Command], "saved": yes}
	if !yes {
		return report, nil
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".lbctl-policy-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(append(data, '\n'))
	if err = f.Close(); err != nil {
		return nil, err
	}
	if writeErr != nil {
		return nil, writeErr
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return nil, err
	}
	return report, nil
}
