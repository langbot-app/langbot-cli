package edge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/result"
)

type skillPackage struct {
	Digest string `json:"digest"`
	Files  []struct {
		Path       string `json:"path"`
		Content    []byte `json:"content_base64"`
		Executable bool   `json:"executable"`
	} `json:"files"`
}

// Match Core's sha256-tree-v1 manifest. Keep the original file order and
// canonical key order, including literal UTF-8 and shell metacharacters.
func (s skillPackage) verify() error {
	bad := result.New("incompatible", "Invalid Skill tree, file name or digest")
	if len(s.Files) == 0 || len(s.Files) > 2048 {
		return bad
	}
	var n int
	seen := make(map[string]bool)
	entries := make([]map[string]any, 0, len(s.Files))
	for _, f := range s.Files {
		n += len(f.Content)
		if n > 32<<20 || seen[f.Path] || !fs.ValidPath(f.Path) || f.Path == "." || strings.ContainsAny(f.Path, "\\\x00:") || !filepath.IsLocal(f.Path) {
			return bad
		}
		seen[f.Path] = true
		entries = append(entries, map[string]any{"path": f.Path, "size": len(f.Content), "executable": f.Executable, "sha256": fmt.Sprintf("%x", sha256.Sum256(f.Content))})
	}
	var canonical bytes.Buffer
	enc := json.NewEncoder(&canonical)
	enc.SetEscapeHTML(false)
	if enc.Encode(map[string]any{"algorithm": "sha256-tree-v1", "files": entries, "total_bytes": n}) != nil {
		return bad
	}
	// encoding/json always escapes these two Unicode separators. Only replace
	// actual escape sequences, never a user's literal backslash (forbidden above).
	value := strings.NewReplacer(`\u2028`, "\u2028", `\u2029`, "\u2029").Replace(strings.TrimSuffix(canonical.String(), "\n"))
	if "sha256:"+fmt.Sprintf("%x", sha256.Sum256([]byte(value))) != s.Digest {
		return bad
	}
	return nil
}

func (c *Client) Skill(ctx context.Context, name, guide string) (any, error) {
	// The daemon owns the temporary inbox. Never place a projection directly
	// in the reusable project directory, even if the marker is missing.
	inbox := filepath.Dir(guide)
	leaf := filepath.Base(inbox)
	if filepath.Base(guide) != "SKILL.md" || filepath.Dir(inbox) != c.dir || !strings.HasPrefix(leaf, ".lbctl-inbox-") {
		return nil, result.New("input", "No active run inbox")
	}
	session, err := c.localRoot()
	if err != nil {
		return nil, err
	}
	defer session.Close()
	if info, err := session.Lstat(leaf); err != nil || !info.IsDir() {
		return nil, result.New("input", "Run inbox is unavailable")
	}
	root, err := session.OpenRoot(leaf)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	payload, _ := json.Marshal(map[string]string{"name": name})
	body, _, err := c.post(ctx, "skill.read", payload, nil, 48<<20)
	if err != nil {
		return nil, err
	}
	var s skillPackage
	if json.Unmarshal(body, &s) != nil {
		return nil, result.New("server", "Invalid Skill package")
	}
	if err = s.verify(); err != nil {
		return nil, err
	}
	dest := ".lbctl-skill-" + strings.TrimPrefix(s.Digest, "sha256:")
	report := map[string]any{"name": name, "digest": s.Digest, "path": filepath.Join(inbox, dest)}
	if _, err := root.Lstat(dest); err == nil {
		if s.matches(root, dest) {
			return report, nil
		}
		return nil, result.New("precondition", "The local Skill tree differs from its authorized revision")
	}
	stage := ".lbctl-stage-" + rand.Text()
	if err := root.Mkdir(stage, 0700); err != nil {
		return nil, err
	}
	defer removeTree(root, stage)
	for _, f := range s.Files {
		path := filepath.Join(stage, f.Path)
		if err = root.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		mode := os.FileMode(0400)
		if f.Executable {
			mode = 0500
		}
		file, err := root.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
		if err != nil {
			return nil, err
		}
		_, writeErr := file.Write(f.Content)
		if err = file.Close(); err != nil {
			return nil, err
		}
		if writeErr != nil {
			return nil, writeErr
		}
	}
	if err = fs.WalkDir(root.FS(), stage, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return root.Chmod(filepath.FromSlash(path), 0500)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err = root.Rename(stage, dest); err != nil && !s.matches(root, dest) {
		return nil, err
	}
	return report, nil
}

func (s skillPackage) matches(root *os.Root, dest string) bool {
	expected := make(map[string]int)
	for i, f := range s.Files {
		expected[filepath.Join(dest, f.Path)] = i
	}
	err := fs.WalkDir(root.FS(), dest, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		path = filepath.FromSlash(path)
		idx, ok := expected[path]
		if !ok || !e.Type().IsRegular() {
			return fs.ErrInvalid
		}
		info, err := e.Info()
		file := s.Files[idx]
		if err != nil || info.Size() != int64(len(file.Content)) || info.Mode().Perm()&0222 != 0 || runtime.GOOS != "windows" && file.Executable != (info.Mode().Perm()&0111 != 0) {
			return fs.ErrInvalid
		}
		body, err := root.ReadFile(path)
		if err != nil || !bytes.Equal(body, file.Content) {
			return fs.ErrInvalid
		}
		delete(expected, path)
		return nil
	})
	return err == nil && len(expected) == 0
}

// Restore traversal permissions on directories created for this run. WalkDir
// never follows symlinks. Both traversal and deletion stay below the open root.
func removeTree(root *os.Root, name string) error {
	if _, err := root.Lstat(name); os.IsNotExist(err) {
		return nil
	}
	err := fs.WalkDir(root.FS(), name, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return root.Chmod(filepath.FromSlash(path), 0700)
		}
		if runtime.GOOS == "windows" && e.Type().IsRegular() {
			return root.Chmod(filepath.FromSlash(path), 0600)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return root.RemoveAll(name)
}
