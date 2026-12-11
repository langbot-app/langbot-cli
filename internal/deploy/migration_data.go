package deploy

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type MigrationSize struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

func MigrationData(ctx context.Context, source, destination string) (MigrationSize, []string, error) {
	var size MigrationSize
	skipped := []string{}
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		portable := filepath.ToSlash(rel)
		if entry.IsDir() {
			parts := strings.Split(portable, "/")
			if portable == "cache" || portable == "plugin-runtime/environments" || entry.Name() == "__pycache__" || entry.Name() == ".cache" || (len(parts) == 3 && parts[0] == "plugins" && parts[2] == ".venv") {
				skipped = append(skipped, portable)
				return filepath.SkipDir
			}
			if destination != "" {
				return os.MkdirAll(filepath.Join(destination, rel), 0700)
			}
			return nil
		}
		if rel == "." || !entry.Type().IsRegular() {
			return fmt.Errorf("unsupported migration data path: %s", portable)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		var copied int64
		if destination == "" {
			copied = info.Size()
		} else {
			input, err := os.Open(path)
			if err != nil {
				return err
			}
			defer input.Close()
			output, err := os.OpenFile(filepath.Join(destination, rel), os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600|info.Mode().Perm()&0100)
			if err != nil {
				return err
			}
			copied, err = io.Copy(output, contextReader{ctx: ctx, Reader: input})
			closeErr := output.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		}
		size.Files++
		size.Bytes += copied
		return nil
	})
	return size, skipped, err
}

func CheckMigrationSpace(target string, size MigrationSize) error {
	free, err := availableBytes(target)
	if err != nil {
		return err
	}
	if free < uint64(size.Bytes) {
		return fmt.Errorf("insufficient space on target: need %d bytes, available %d", size.Bytes, free)
	}
	return nil
}
