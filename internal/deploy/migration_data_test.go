package deploy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMigrationCopySkipsPluginVenvAndKeepsStorage(t *testing.T) {
	source := t.TempDir()
	dest := t.TempDir()
	for _, name := range []string{"plugins/hello/.venv/file", "plugins/hello/main.py", "cache/file", "langbot.db", "chroma/index", "plugins/hello/state/cache/value", "plugin-runtime/environments/sha256/env", "plugin-runtime/artifacts/sha256/pkg", "plugin-runtime/installations/id/state"} {
		file := filepath.Join(source, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	size, skipped, err := MigrationData(t.Context(), source, dest)
	if err != nil || size.Files != 6 || size.Bytes != 24 || !slices.Equal(skipped, []string{"cache", "plugin-runtime/environments", "plugins/hello/.venv"}) {
		t.Fatal(size, skipped, err)
	}
	if _, err = os.Stat(filepath.Join(dest, "plugins/hello/.venv")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
