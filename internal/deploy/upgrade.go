package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/langbot-app/langbot-cli/internal/i18n"
	"go.yaml.in/yaml/v3"
)

const upgradeStateFile = "upgrade-state.yaml"

type UpgradeState struct {
	SchemaVersion    int         `json:"schema_version" yaml:"schema_version"`
	DeploymentID     string      `json:"deployment_id" yaml:"deployment_id"`
	SourceVersion    string      `json:"source_version" yaml:"source_version"`
	TargetVersion    string      `json:"target_version" yaml:"target_version"`
	SourceImage      string      `json:"source_image" yaml:"source_image"`
	TargetImage      string      `json:"target_image" yaml:"target_image"`
	SourceCompose    string      `json:"source_compose_digest" yaml:"source_compose_digest"`
	TargetCompose    string      `json:"target_compose_digest" yaml:"target_compose_digest"`
	TargetDigest     string      `json:"target_image_digest,omitempty" yaml:"target_image_digest,omitempty"`
	Profile          string      `json:"profile" yaml:"profile"`
	Database         string      `json:"database" yaml:"database"`
	DataDir          string      `json:"data_dir" yaml:"data_dir"`
	BackupDir        string      `json:"backup_dir,omitempty" yaml:"backup_dir,omitempty"`
	DiskFreeBytes    uint64      `json:"disk_free_bytes" yaml:"disk_free_bytes"`
	DataBytes        int64       `json:"data_bytes" yaml:"data_bytes"`
	BeforeStatus     string      `json:"before_status" yaml:"before_status"`
	BeforeContainers []Container `json:"before_containers,omitempty" yaml:"before_containers,omitempty"`
	Phase            string      `json:"phase" yaml:"phase"`
	FailureStep      string      `json:"failure_step,omitempty" yaml:"failure_step,omitempty"`
	RetriedAfter     string      `json:"retried_after,omitempty" yaml:"retried_after,omitempty"`
	UpdatedAt        time.Time   `json:"updated_at" yaml:"updated_at"`
}

type BackupFile struct {
	Path   string `json:"path" yaml:"path"`
	Size   int64  `json:"size" yaml:"size"`
	SHA256 string `json:"sha256" yaml:"sha256"`
}

type BackupManifest struct {
	SourceVersion string       `json:"source_version" yaml:"source_version"`
	ComposeDigest string       `json:"compose_digest" yaml:"compose_digest"`
	Files         []BackupFile `json:"files" yaml:"files"`
}

func CompareReleaseVersions(current, target string) (int, error) {
	if !releaseVersionPattern.MatchString(current) || !releaseVersionPattern.MatchString(target) {
		return 0, errors.New(i18n.T("Current and target versions must both be stable vX.Y.Z Release tags"))
	}
	left, right := strings.Split(current[1:], "."), strings.Split(target[1:], ".")
	for i := range left {
		a, aErr := strconv.ParseUint(left[i], 10, 64)
		b, bErr := strconv.ParseUint(right[i], 10, 64)
		if aErr != nil || bErr != nil {
			return 0, errors.New(i18n.T("Release tag version exceeds the supported range"))
		}
		if a < b {
			return -1, nil
		}
		if a > b {
			return 1, nil
		}
	}
	return 0, nil
}

func ComposeForUpgrade(record Record, dir, version string) ([]byte, string, error) {
	return ComposeForUpgradeWithIndex(record, dir, version, record.PyPIIndex)
}

func ComposeForUpgradeWithIndex(record Record, dir, version, index string) ([]byte, string, error) {
	if err := validateUpgradeLayout(record, dir); err != nil {
		return nil, "", err
	}
	if !releaseVersionPattern.MatchString(version) {
		return nil, "", errors.New(i18n.T("Version must be a stable Release tag in vX.Y.Z format"))
	}
	if !IsAdoptedLayout(record) {
		ports := defaultInstallPorts()
		if record.InstallPorts != nil {
			ports = *record.InstallPorts
		}
		updated := []byte(renderCompose(ImageRepository(record)+":"+version, version, record.Port, filepath.Join(dir, "data", "box"), ports))
		updated = composePackageIndex(updated, index)
		updated = composeAutostart(updated, record.Autostart)
		return updated, fileDigest(updated), nil
	}
	content, err := os.ReadFile(record.ComposeFile)
	if err != nil {
		return nil, "", err
	}
	updated, err := replaceComposeImages(content, DefaultImageRepository+":"+version)
	if err != nil {
		return nil, "", err
	}
	updated, err = addDeployEnvironment(updated)
	if err != nil {
		return nil, "", err
	}
	return updated, fileDigest(updated), nil
}

func IsAdoptedLayout(record Record) bool {
	return record.Asset.Name == filepath.Base(record.ComposeFile)
}

func validateUpgradeLayout(record Record, dir string) error {
	if !IsAdoptedLayout(record) {
		return ValidateOwnedLayout(record, dir)
	}
	if record.Driver != DriverDockerCompose || !filepath.IsAbs(record.ComposeFile) ||
		!regularFile(record.ComposeFile) || record.DataDir != filepath.Join(filepath.Dir(record.ComposeFile), "data") ||
		!releaseVersionPattern.MatchString(record.CoreVersion) || !ValidProfile(record.Profile) {
		return errors.New(i18n.T("Adopted Compose or data directory is outside the supported upgrade scope"))
	}
	if fileDigestPath(record.ComposeFile) != record.Asset.Digest {
		return errors.New(i18n.T("Adopted Compose assets changed; run adopt again before upgrading"))
	}
	return nil
}

func ValidateOwnedLayout(record Record, dir string) error {
	if record.Driver != DriverDockerCompose || !ValidComposeProject(record.ComposeProject) ||
		(record.InstallPorts == nil && record.ComposeProject != DefaultComposeProject) ||
		record.ComposeFile != filepath.Join(dir, "compose.yaml") || record.EnvFile != filepath.Join(dir, ".env") ||
		record.DataDir != filepath.Join(dir, "data") || !ownedImageReference(record) ||
		record.Endpoint != fmt.Sprintf("http://127.0.0.1:%d", record.Port) ||
		!regularFile(record.EnvFile) || !releaseVersionPattern.MatchString(record.CoreVersion) {
		return errors.New(i18n.T("Only default Compose deployments installed by lbctl are supported"))
	}
	if !ValidProfile(record.Profile) {
		return errors.New(i18n.T("Unsupported deployment profile"))
	}
	ports := defaultInstallPorts()
	if record.InstallPorts != nil {
		ports = *record.InstallPorts
	}
	if _, err := ports.hostPorts(record.Port); err != nil {
		return errors.New(i18n.T("Invalid deployment record port mapping"))
	}
	actual, err := os.ReadFile(record.ComposeFile)
	if err != nil {
		return err
	}
	for _, renderer := range []bool{true, false} {
		current := []byte(renderComposeLayout(record.Asset.Name, record.CoreVersion, record.Port, filepath.Join(dir, "data", "box"), ports, renderer))
		current = composePackageIndex(current, record.PyPIIndex)
		current = composeAutostart(current, record.Autostart)
		legacy := []byte(strings.Replace(string(current), deployComposeEnvironment, "", 1))
		if equalDigest(actual, current) || equalDigest(actual, legacy) {
			return nil
		}
	}
	return errors.New(i18n.T("Compose assets have changed"))
}

func ownedImageReference(record Record) bool {
	return record.Asset.Name == ImageRepository(record)+":"+record.CoreVersion ||
		(digestPattern.MatchString(record.Asset.Digest) && record.Asset.Name == ImageRepository(record)+"@"+record.Asset.Digest)
}

func PinComposeImage(content []byte, source, target string) []byte {
	version := source[strings.LastIndex(source, ":")+1:]
	replace := strings.NewReplacer("\n    image: "+source+"\n", "\n    image: "+target+"\n",
		"\n    image: "+rendererImage(source, version)+"\n", "\n    image: "+rendererImage(target, version)+"\n")
	return []byte(replace.Replace(string(content)))
}

func InspectUpgradeData(record Record) (dataBytes int64, freeBytes uint64, err error) {
	defer func() {
		if errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf(i18n.T("Insufficient backup permissions: %w; use sudo or chown the data and backup directories"), err)
		}
	}()
	backupRoot := filepath.Join(filepath.Dir(record.DataDir), "backups")
	if _, statErr := os.Stat(backupRoot); os.IsNotExist(statErr) {
		backupRoot = filepath.Dir(backupRoot)
	} else if statErr != nil {
		return 0, 0, statErr
	}
	probe, err := os.CreateTemp(backupRoot, ".lbctl-write-check-*")
	if err != nil {
		return 0, 0, err
	}
	probe.Close()
	if err := os.Remove(probe.Name()); err != nil {
		return 0, 0, err
	}
	configPath := filepath.Join(record.DataDir, "config.yaml")
	if !regularFile(configPath) {
		return 0, 0, errors.New(i18n.T("Missing readable local configuration; cannot confirm backup scope"))
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return 0, 0, err
	}
	var config struct {
		Database struct {
			Use    string `yaml:"use"`
			SQLite struct {
				Path string `yaml:"path"`
			} `yaml:"sqlite"`
		} `yaml:"database"`
		VDB struct {
			Use string `yaml:"use"`
		} `yaml:"vdb"`
		Storage struct {
			Use string `yaml:"use"`
		} `yaml:"storage"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return 0, 0, errors.New(i18n.T("Unable to parse local configuration"))
	}
	if config.Database.Use != "sqlite" || config.VDB.Use != "chroma" || config.Storage.Use != "local" ||
		(config.Database.SQLite.Path != "data/langbot.db" && config.Database.SQLite.Path != "./data/langbot.db") {
		return 0, 0, errors.New(i18n.T("Current persistence configuration is outside the fully backed-up default local mode"))
	}
	var total int64
	err = filepath.WalkDir(record.DataDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return fmt.Errorf(i18n.T("Data directory contains an unsupported path: %s"), path)
		}
		if info.Mode().IsRegular() {
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			if err := file.Close(); err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	free, err := availableBytes(record.DataDir)
	if err != nil {
		return 0, 0, err
	}
	if total < 0 || free < uint64(total)+1<<30 {
		return total, free, errors.New(i18n.T("Insufficient backup space; retain at least 1 GiB extra"))
	}
	return total, free, nil
}

func ReadUpgradeState(dir string) (UpgradeState, error) {
	path := filepath.Join(dir, upgradeStateFile)
	info, err := os.Lstat(path)
	if err != nil {
		return UpgradeState{}, err
	}
	if !info.Mode().IsRegular() {
		return UpgradeState{}, ErrCorrupt
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return UpgradeState{}, err
	}
	var state UpgradeState
	if err := yaml.Unmarshal(data, &state); err != nil || state.SchemaVersion != 1 || state.DeploymentID == "" || state.Phase == "" {
		return UpgradeState{}, ErrCorrupt
	}
	return state, nil
}

func WriteUpgradeState(dir string, state UpgradeState) error {
	if state.DeploymentID == "" || state.Phase == "" {
		return ErrCorrupt
	}
	state.SchemaVersion = 1
	state.UpdatedAt = time.Now().UTC()
	data, err := yaml.Marshal(state)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, upgradeStateFile), data, 0o600)
}

func WriteUpgradeCompose(record Record, content []byte) error {
	if !regularFile(record.ComposeFile) {
		return ErrNotManaged
	}
	return writeAtomic(record.ComposeFile, content, 0o600)
}

func CreateUpgradeBackup(ctx context.Context, record Record, state UpgradeState, recordDir string, runners ...Runner) (string, error) {
	root := filepath.Join(filepath.Dir(record.DataDir), "backups")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", ErrNotManaged
	}
	tmp, err := os.MkdirTemp(root, ".upgrade-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o700); err != nil {
		return "", err
	}
	manifest := BackupManifest{SourceVersion: state.SourceVersion, ComposeDigest: state.SourceCompose, Files: []BackupFile{}}
	sources := []struct{ path, dest string }{{record.DataDir, "data"}, {record.ComposeFile, "compose.yaml"}, {filepath.Join(recordDir, recordFileName), recordFileName}}
	if len(runners) != 0 {
		if err := copyDockerUpgradeData(ctx, runners[0], record, tmp, false); err != nil {
			return "", err
		}
		sources[0].path = filepath.Join(tmp, "data")
	}
	envFile := record.EnvFile
	if envFile == "" {
		candidate := filepath.Join(filepath.Dir(record.ComposeFile), ".env")
		if _, err := os.Lstat(candidate); err == nil {
			envFile = candidate
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if envFile != "" {
		sources = append(sources, struct{ path, dest string }{envFile, ".env"})
	}
	for _, source := range sources {
		err := filepath.WalkDir(source.path, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(source.path, path)
			if err != nil {
				return err
			}
			name := filepath.Join(source.dest, rel)
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
				return errors.New(i18n.T("Backup source contains unsupported file types"))
			}
			dest := filepath.Join(tmp, name)
			if path == dest {
				if info.Mode().IsRegular() {
					manifest.Files = append(manifest.Files, BackupFile{Path: name, Size: info.Size(), SHA256: fileDigestPathContext(ctx, path)})
				}
				return nil
			}
			if info.IsDir() {
				return os.MkdirAll(dest, 0o700)
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
				return err
			}
			size, digest, err := copyAndHash(ctx, path, dest)
			if err != nil {
				return err
			}
			manifest.Files = append(manifest.Files, BackupFile{Path: name, Size: size, SHA256: digest})
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	encoded, err := yaml.Marshal(manifest)
	if err != nil {
		return "", err
	}
	if err := writeAtomic(filepath.Join(tmp, "manifest.yaml"), encoded, 0o600); err != nil {
		return "", err
	}
	if err := verifyUpgradeBackup(ctx, tmp); err != nil {
		return "", err
	}
	final := filepath.Join(root, "upgrade-"+time.Now().UTC().Format("20060102T150405.000000000"))
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	return final, nil
}

func VerifyUpgradeBackup(dir string) error {
	return verifyUpgradeBackup(context.Background(), dir)
}

func verifyUpgradeBackup(ctx context.Context, dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.yaml"))
	if err != nil {
		return err
	}
	var manifest BackupManifest
	if err := yaml.Unmarshal(data, &manifest); err != nil || len(manifest.Files) == 0 {
		return ErrCorrupt
	}
	for _, file := range manifest.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		clean := filepath.Clean(file.Path)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return ErrCorrupt
		}
		path := filepath.Join(dir, clean)
		if !regularFile(path) {
			return ErrCorrupt
		}
		info, err := os.Stat(path)
		if err != nil || info.Size() != file.Size || fileDigestPathContext(ctx, path) != file.SHA256 {
			return ErrCorrupt
		}
	}
	return nil
}

func copyAndHash(ctx context.Context, source, destination string) (int64, string, error) {
	in, err := os.Open(source)
	if err != nil {
		return 0, "", err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, "", err
	}
	defer out.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(out, hash), contextReader{ctx: ctx, Reader: in})
	if err != nil {
		return 0, "", err
	}
	if err := out.Sync(); err != nil {
		return 0, "", err
	}
	return size, "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func fileDigestPath(path string) string {
	return fileDigestPathContext(context.Background(), path)
}

func fileDigestPathContext(ctx context.Context, path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, contextReader{ctx: ctx, Reader: file}); err != nil {
		return ""
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(data)
}

func fileDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func equalDigest(left, right []byte) bool { return fileDigest(left) == fileDigest(right) }

func CheckUpgradeInterrupted(dir string) error {
	state, err := ReadUpgradeState(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if state.Phase != "completed" {
		return errors.New(i18n.T("An upgrade is unfinished; run status and doctor first"))
	}
	return nil
}

// UpgradeBackup describes observed metadata, not a promise that restoration is safe.
type UpgradeBackup struct {
	Path                   string              `json:"path" yaml:"path"`
	CreatedAt              time.Time           `json:"created_at" yaml:"created_at"`
	MetadataStatus         string              `json:"metadata_status" yaml:"metadata_status"`
	SourceVersion          string              `json:"source_version,omitempty" yaml:"source_version,omitempty"`
	ManifestPayloadBytes   *int64              `json:"manifest_payload_bytes,omitempty" yaml:"manifest_payload_bytes,omitempty"`
	PayloadVerified        bool                `json:"payload_verified" yaml:"payload_verified"`
	CurrentStateReferenced bool                `json:"current_state_referenced" yaml:"current_state_referenced"`
	CurrentState           *UpgradeBackupState `json:"current_state,omitempty" yaml:"current_state,omitempty"`
	DataPresent            *bool               `json:"data_present,omitempty" yaml:"data_present,omitempty"`
	FailedDataPresent      *bool               `json:"failed_data_present,omitempty" yaml:"failed_data_present,omitempty"`
}

type UpgradeBackupState struct {
	Phase         string `json:"phase" yaml:"phase"`
	FailureStep   string `json:"failure_step,omitempty" yaml:"failure_step,omitempty"`
	TargetVersion string `json:"target_version,omitempty" yaml:"target_version,omitempty"`
}

type UpgradeBackupIssue struct {
	Path string `json:"path" yaml:"path"`
	Code string `json:"code" yaml:"code"`
}

type UpgradeBackupInventory struct {
	DeploymentID string               `json:"deployment_id" yaml:"deployment_id"`
	Driver       string               `json:"driver" yaml:"driver"`
	Root         string               `json:"backup_root" yaml:"backup_root"`
	Backups      []UpgradeBackup      `json:"backups" yaml:"backups"`
	Issues       []UpgradeBackupIssue `json:"issues" yaml:"issues"`
	Partial      bool                 `json:"partial" yaml:"partial"`
}

const upgradeMetadataLimit = 1 << 20

// ListUpgradeBackups reads only the recorded backup layout and bounded YAML metadata.
// It never invokes a runtime, reads payload bodies or hashes backup data.
func ListUpgradeBackups(ctx context.Context, dir string) (UpgradeBackupInventory, error) {
	inventory := UpgradeBackupInventory{Backups: []UpgradeBackup{}, Issues: []UpgradeBackupIssue{}}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return inventory, err
	}
	record, err := (Store{Dir: dir}).Read()
	if err != nil {
		return inventory, err
	}
	if record.DeploymentID == "" || (record.Driver != DriverDockerCompose && record.Driver != DriverNative) {
		return inventory, ErrNotManaged
	}
	inventory.DeploymentID, inventory.Driver = record.DeploymentID, record.Driver
	rootPath := filepath.Join(dir, "backups")
	prefix := "native-"
	if record.Driver == DriverDockerCompose {
		if !filepath.IsAbs(record.DataDir) {
			return inventory, ErrCorrupt
		}
		rootPath, prefix = filepath.Join(filepath.Dir(record.DataDir), "backups"), "upgrade-"
	}
	inventory.Root = rootPath
	issue := func(path, code string) {
		inventory.Partial = true
		inventory.Issues = append(inventory.Issues, UpgradeBackupIssue{Path: path, Code: code})
	}
	var state UpgradeState
	if record.Driver == DriverDockerCompose {
		info, statErr := os.Lstat(filepath.Join(dir, upgradeStateFile))
		if statErr == nil && info.Mode().IsRegular() && info.Size() <= upgradeMetadataLimit {
			state, err = ReadUpgradeState(dir)
			if err != nil {
				issue(filepath.Join(dir, upgradeStateFile), "state_unavailable")
			} else if state.DeploymentID != record.DeploymentID {
				issue(filepath.Join(dir, upgradeStateFile), "state_identity_mismatch")
				state = UpgradeState{}
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			issue(filepath.Join(dir, upgradeStateFile), "state_unavailable")
		}
	}
	referencePath := ""
	if state.DeploymentID == record.DeploymentID && filepath.IsAbs(state.BackupDir) && sameBackupPath(filepath.Dir(state.BackupDir), rootPath) {
		name := filepath.Base(state.BackupDir)
		if stamp, err := time.Parse("20060102T150405.000000000", strings.TrimPrefix(name, prefix)); err == nil && prefix+stamp.Format("20060102T150405.000000000") == name {
			referencePath = filepath.Clean(state.BackupDir)
		}
	}
	referenceSeen := false
	// Inspect ancestors only; never recurse or follow a symlink to another root.
	for current := rootPath; ; current = filepath.Dir(current) {
		info, statErr := os.Lstat(current)
		if errors.Is(statErr, os.ErrNotExist) && current == rootPath {
			if referencePath != "" {
				issue(referencePath, "referenced_backup_missing")
			}
			return inventory, nil
		}
		if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return inventory, ErrNotManaged
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return inventory, err
	}
	defer root.Close()
	entries, err := root.Open(".")
	if err != nil {
		return inventory, err
	}
	defer entries.Close()
	for {
		batch, readErr := entries.ReadDir(128)
		for _, entry := range batch {
			if err := ctx.Err(); err != nil {
				inventory.Partial = true
				return inventory, err
			}
			name := entry.Name()
			stamp := strings.TrimPrefix(name, prefix)
			created, parseErr := time.Parse("20060102T150405.000000000", stamp)
			if !strings.HasPrefix(name, prefix) || parseErr != nil || prefix+created.Format("20060102T150405.000000000") != name {
				continue
			}
			backupPath := filepath.Join(rootPath, name)
			if referencePath != "" && sameBackupPath(referencePath, backupPath) {
				referenceSeen = true
			}
			info, statErr := root.Lstat(name)
			if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				issue(backupPath, "unsafe_backup_path")
				continue
			}
			item := UpgradeBackup{Path: backupPath, CreatedAt: created.UTC(), MetadataStatus: "metadata_only"}
			if record.Driver == DriverNative {
				for _, child := range []string{"data", "failed-data"} {
					childInfo, childErr := root.Lstat(filepath.Join(name, child))
					present := childErr == nil && childInfo.IsDir() && childInfo.Mode()&os.ModeSymlink == 0
					if child == "data" {
						item.DataPresent = &present
					} else {
						item.FailedDataPresent = &present
					}
					if childErr != nil && !errors.Is(childErr, os.ErrNotExist) || childErr == nil && !present || child == "data" && !present {
						item.MetadataStatus = "incomplete"
						issue(filepath.Join(backupPath, child), "native_data_unavailable")
					}
				}
			} else {
				var snapshot Record
				if readUpgradeMetadata(root, filepath.Join(name, recordFileName), &snapshot) != nil || snapshot.SchemaVersion != RecordSchemaVersion || snapshot.ManagedBy != managedMarker || snapshot.DeploymentID == "" || (snapshot.Driver != "" && snapshot.Driver != DriverDockerCompose) {
					issue(backupPath, "snapshot_identity_unavailable")
					continue
				}
				if snapshot.DeploymentID != record.DeploymentID {
					if referencePath != "" && sameBackupPath(referencePath, backupPath) {
						issue(backupPath, "referenced_backup_identity_mismatch")
					}
					continue
				}
				item.MetadataStatus = "incomplete"
				var manifest BackupManifest
				if readUpgradeMetadata(root, filepath.Join(name, "manifest.yaml"), &manifest) != nil {
					issue(backupPath, "manifest_unavailable_or_too_large")
				} else if snapshot.CoreVersion != "" && manifest.SourceVersion != "" && snapshot.CoreVersion != manifest.SourceVersion {
					issue(backupPath, "manifest_source_mismatch")
				} else if total, valid := upgradeManifestBytes(manifest); valid {
					item.SourceVersion, item.ManifestPayloadBytes, item.MetadataStatus = manifest.SourceVersion, &total, "recorded"
				} else {
					issue(backupPath, "manifest_invalid")
				}
				if state.DeploymentID == record.DeploymentID && filepath.IsAbs(state.BackupDir) && sameBackupPath(state.BackupDir, backupPath) {
					item.CurrentStateReferenced = true
					if item.SourceVersion == "" || item.SourceVersion == state.SourceVersion {
						item.CurrentState = &UpgradeBackupState{Phase: state.Phase, FailureStep: state.FailureStep, TargetVersion: state.TargetVersion}
					} else {
						issue(backupPath, "state_source_mismatch")
					}
				}
			}
			inventory.Backups = append(inventory.Backups, item)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			issue(rootPath, "backup_directory_unavailable")
			break
		}
	}
	if referencePath != "" && !referenceSeen {
		issue(referencePath, "referenced_backup_missing")
	}
	sort.Slice(inventory.Backups, func(i, j int) bool { return inventory.Backups[i].Path > inventory.Backups[j].Path })
	sort.Slice(inventory.Issues, func(i, j int) bool { return inventory.Issues[i].Path < inventory.Issues[j].Path })
	return inventory, nil
}

func sameBackupPath(left, right string) bool {
	left, right = filepath.Clean(left), filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func readUpgradeMetadata(root *os.Root, name string, value any) error {
	parts := strings.Split(name, string(filepath.Separator))
	for index := range parts {
		info, err := root.Lstat(filepath.Join(parts[:index+1]...))
		if err != nil || info.Mode()&os.ModeSymlink != 0 || index < len(parts)-1 && !info.IsDir() || index == len(parts)-1 && (!info.Mode().IsRegular() || info.Size() > upgradeMetadataLimit) {
			return ErrCorrupt
		}
	}
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := yaml.NewDecoder(io.LimitReader(file, upgradeMetadataLimit+1))
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return ErrCorrupt
	}
	return nil
}

func upgradeManifestBytes(manifest BackupManifest) (int64, bool) {
	if manifest.SourceVersion == "" || !digestPattern.MatchString(manifest.ComposeDigest) || len(manifest.Files) == 0 {
		return 0, false
	}
	seen := map[string]bool{}
	var total int64
	for _, file := range manifest.Files {
		clean := filepath.Clean(file.Path)
		if file.Path == "" || clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || file.Size < 0 || file.Size > math.MaxInt64-total || !digestPattern.MatchString(file.SHA256) {
			return 0, false
		}
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return 0, false
		}
		seen[key], total = true, total+file.Size
	}
	return total, true
}
