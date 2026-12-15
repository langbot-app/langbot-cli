package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/telemetry"
	"go.yaml.in/yaml/v3"
)

const (
	RecordSchemaVersion  = 1
	DriverDockerCompose  = "docker_compose"
	DriverNativeProcess  = "native_process"
	DriverNative         = "native"
	localContextRequired = "Current Docker context points to a remote daemon; local lifecycle requires a local daemon"
	managedMarker        = "lbctl-managed"
	markerFileName       = ".lbctl-managed"
	recordFileName       = "deployment.yaml"
	defaultPort          = 5300
)

var (
	ErrNotInstalled = i18n.Error("Local deployment is not installed")
	ErrNotManaged   = i18n.Error("Target directory is not managed by lbctl")
	ErrCorrupt      = i18n.Error("Local deployment record is corrupt")
)

// Record 是本地部署的唯一持久化描述，不保存 Workspace API Key。
type Record struct {
	PyPIIndexSource         string        `yaml:"pypi_index_source,omitempty" json:"pypi_index_source,omitempty"`
	Name                    string        `yaml:"name,omitempty" json:"name,omitempty"`
	Region                  string        `yaml:"region,omitempty" json:"region,omitempty"`
	PyPIIndex               string        `yaml:"pypi_index,omitempty" json:"pypi_index,omitempty"`
	PythonMirror            string        `yaml:"python_mirror,omitempty" json:"python_mirror,omitempty"`
	ImageRepository         string        `yaml:"image_repository,omitempty" json:"image_repository,omitempty"`
	ImageRepositoryExplicit bool          `yaml:"image_repository_explicit,omitempty" json:"image_repository_explicit,omitempty"`
	ServiceManager          string        `yaml:"service_manager,omitempty" json:"service_manager,omitempty"`
	Autostart               *bool         `yaml:"autostart,omitempty" json:"autostart,omitempty"`
	Uninstalled             bool          `yaml:"uninstalled,omitempty" json:"uninstalled,omitempty"`
	ToolsDir                string        `yaml:"tools_dir,omitempty" json:"tools_dir,omitempty"`
	Extras                  []string      `yaml:"extras,omitempty" json:"extras,omitempty"`
	SchemaVersion           int           `yaml:"schema_version" json:"schema_version"`
	ManagedBy               string        `yaml:"managed_by" json:"managed_by"`
	DeploymentID            string        `yaml:"deployment_id" json:"deployment_id"`
	InstanceUUID            string        `yaml:"instance_uuid,omitempty" json:"instance_uuid,omitempty"`
	Driver                  string        `yaml:"driver" json:"driver"`
	CoreVersion             string        `yaml:"core_version" json:"core_version"`
	Profile                 string        `yaml:"profile" json:"profile"`
	ComposeProject          string        `yaml:"compose_project" json:"compose_project"`
	ComposeFile             string        `yaml:"compose_file" json:"compose_file"`
	EnvFile                 string        `yaml:"env_file,omitempty" json:"env_file,omitempty"`
	DataDir                 string        `yaml:"data_dir" json:"data_dir"`
	Endpoint                string        `yaml:"endpoint" json:"endpoint"`
	Port                    int           `yaml:"port" json:"port"`
	InstallPorts            *InstallPorts `yaml:"install_ports,omitempty" json:"install_ports,omitempty"`
	// NativeDebugPort is the Plugin Runtime debug port of a native instance.
	// Zero means the Core default 5401.
	NativeDebugPort int        `yaml:"native_debug_port,omitempty" json:"native_debug_port,omitempty"`
	Asset           AssetInfo  `yaml:"asset" json:"asset"`
	UpdatedAt       time.Time  `yaml:"updated_at" json:"updated_at"`
	MigratedTo      string     `yaml:"migrated_to,omitempty" json:"migrated_to,omitempty"`
	MigratedAt      *time.Time `yaml:"migrated_at,omitempty" json:"migrated_at,omitempty"`
}

type AssetInfo struct {
	Name   string `yaml:"name" json:"name"`
	Digest string `yaml:"digest" json:"digest"`
}

type Check struct {
	Name   string `json:"name" yaml:"name"`
	Status string `json:"status" yaml:"status"`
	Reason string `json:"reason" yaml:"reason"`
	Detail any    `json:"detail,omitempty" yaml:"detail,omitempty"`
}

type Container struct {
	Name    string `json:"name" yaml:"name"`
	Service string `json:"service" yaml:"service"`
	State   string `json:"state" yaml:"state"`
	Health  string `json:"health,omitempty" yaml:"health,omitempty"`
}

type CommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner 只允许调用固定的 docker/docker compose 可执行文件。
type Runner interface {
	Docker(context.Context, ...string) (CommandResult, error)
	Compose(context.Context, Record, ...string) (CommandResult, error)
}

type StreamRunner interface {
	ComposeStream(context.Context, Record, io.Writer, io.Writer, ...string) error
}

type ExecFunc func(context.Context, string, ...string) (CommandResult, error)

type DockerRunner struct {
	Exec ExecFunc
}

func (r DockerRunner) Docker(ctx context.Context, args ...string) (CommandResult, error) {
	if len(args) > 1 && args[0] == "pull" {
		host, _, _ := strings.Cut(args[len(args)-1], "/")
		if !strings.ContainsAny(host, ".:") && host != "localhost" {
			host = "registry-1.docker.io"
		}
		telemetry.RecordSource(ctx, "https://"+host+"/v2/")
	}
	if len(args) == 0 {
		return CommandResult{}, errors.New(i18n.T("docker command must not be empty"))
	}
	if len(args) == 1 && args[0] == "--version" {
		return r.exec(ctx, "docker", "--version")
	}
	contextName, result, err := r.localContext(ctx)
	if err != nil {
		return result, err
	}
	return r.exec(ctx, append([]string{"docker", "--context", contextName}, args...)...)
}

func (r DockerRunner) Compose(ctx context.Context, record Record, args ...string) (CommandResult, error) {
	if len(args) == 0 {
		return CommandResult{}, errors.New(i18n.T("docker compose command must not be empty"))
	}
	contextName, result, err := r.localContext(ctx)
	if err != nil {
		return result, err
	}
	record, err = r.resolveComposeProfile(ctx, contextName, record)
	if err != nil {
		return CommandResult{}, err
	}
	return r.runCompose(ctx, contextName, record, args...)
}

func (r DockerRunner) resolveComposeProfile(ctx context.Context, contextName string, record Record) (Record, error) {
	switch strings.ToLower(record.Profile) {
	case "full":
		record.Profile = "all"
	case "all", "box":
		record.Profile = ""
		profiles, err := r.runCompose(ctx, contextName, record, "config", "--profiles")
		if err != nil {
			return record, err
		}
		record.Profile = "all"
		if slices.Contains(strings.Fields(profiles.Stdout), "default") {
			record.Profile = "default"
		}
	}
	return record, nil
}

func (r DockerRunner) runCompose(ctx context.Context, contextName string, record Record, args ...string) (CommandResult, error) {
	if r.Exec != nil {
		return r.exec(ctx, append(r.composeArgs(contextName, record), args...)...)
	}
	return captureDockerCommand(ctx, r.composeCommand(ctx, contextName, record, args...))
}

func (r DockerRunner) ComposeStream(ctx context.Context, record Record, stdout, stderr io.Writer, args ...string) error {
	if len(args) == 0 {
		return errors.New(i18n.T("docker compose command must not be empty"))
	}
	if r.Exec != nil {
		result, err := r.Compose(ctx, record, args...)
		_, _ = io.WriteString(stdout, result.Stdout)
		_, _ = io.WriteString(stderr, result.Stderr)
		return err
	}
	contextName, _, err := r.localContext(ctx)
	if err != nil {
		return err
	}
	record, err = r.resolveComposeProfile(ctx, contextName, record)
	if err != nil {
		return err
	}
	command := r.composeCommand(ctx, contextName, record, args...)
	command.Stdout = stdout
	command.Stderr = stderr
	return command.Run()
}

func (r DockerRunner) composeArgs(contextName string, record Record) []string {
	base := []string{"docker", "--context", contextName, "compose"}
	if record.EnvFile != "" {
		base = append(base, "--env-file", record.EnvFile)
	}
	if record.ComposeProject != "" {
		base = append(base, "--project-name", record.ComposeProject)
	}
	if record.ComposeFile != "" {
		base = append(base, "--project-directory", filepath.Dir(record.ComposeFile))
		base = append(base, "--file", record.ComposeFile)
	}
	if record.Profile == "all" || record.Profile == "default" {
		base = append(base, "--profile", record.Profile)
	}
	return base
}

// Compose paths must not depend on the directory from which lbctl was invoked.
func (r DockerRunner) composeCommand(ctx context.Context, contextName string, record Record, args ...string) *exec.Cmd {
	base := r.composeArgs(contextName, record)
	command := exec.CommandContext(ctx, base[0], append(base[1:], args...)...)
	command.Env = localDockerEnvironment()
	configureCommandCancellation(command)
	if record.ComposeFile == "" {
		return command
	}
	command.Dir = filepath.Dir(record.ComposeFile)
	environment := make([]string, 0, len(command.Env)+1)
	for _, item := range command.Env {
		name, _, _ := strings.Cut(item, "=")
		if !strings.EqualFold(name, "PWD") {
			environment = append(environment, item)
		}
	}
	command.Env = append(environment, "PWD="+composeWorkingPath(command.Dir, runtime.GOOS))
	return command
}

// Docker Desktop Linux bind targets cannot contain a Windows drive colon.
func composeWorkingPath(dir, platform string) string {
	if platform != "windows" {
		return dir
	}
	path := strings.ReplaceAll(dir, "\\", "/")
	if len(path) >= 3 && path[1] == ':' && path[2] == '/' &&
		((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) {
		return "/" + strings.ToLower(path[:1]) + path[2:]
	}
	return path
}

func (r DockerRunner) localContext(ctx context.Context) (string, CommandResult, error) {
	// `docker context inspect` without a name inspects the current context.
	// Unlike `docker context show` (Docker 23+) it also works on Docker 20.10,
	// which is still the default docker.io package on Debian 12.
	inspected, err := r.exec(ctx, "docker", "context", "inspect", "--format", "{{.Name}}\t{{.Endpoints.docker.Host}}")
	if err != nil {
		return "", inspected, err
	}
	name, host, _ := strings.Cut(strings.TrimSpace(inspected.Stdout), "\t")
	name = strings.TrimSpace(name)
	if name == "" {
		return "", inspected, errors.New(i18n.T("Docker context is empty"))
	}
	if !isLocalDockerEndpoint(strings.TrimSpace(host)) {
		inspected.Stderr = i18n.T(localContextRequired)
		return "", inspected, errors.New(inspected.Stderr)
	}
	return name, CommandResult{}, nil
}

func isLocalDockerEndpoint(endpoint string) bool {
	endpoint = strings.ToLower(strings.TrimSpace(endpoint))
	return strings.HasPrefix(endpoint, "unix://") || strings.HasPrefix(endpoint, "npipe://")
}

func (r DockerRunner) exec(ctx context.Context, args ...string) (CommandResult, error) {
	if len(args) == 0 {
		return CommandResult{}, errors.New(i18n.T("docker command must not be empty"))
	}
	if r.Exec != nil {
		return r.Exec(ctx, args[0], args[1:]...)
	}
	command := exec.CommandContext(ctx, args[0], args[1:]...)
	command.Env = localDockerEnvironment()
	configureCommandCancellation(command)
	return captureDockerCommand(ctx, command)
}

// Docker on Windows launches Compose as a child that can retain output pipes.
func configureCommandCancellation(command *exec.Cmd) {
	command.WaitDelay = 2 * time.Second
	if runtime.GOOS != "windows" {
		return
	}
	command.Cancel = func() error {
		if command.Process == nil {
			return os.ErrProcessDone
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		killer := exec.CommandContext(ctx, "taskkill.exe", "/PID", fmt.Sprint(command.Process.Pid), "/T", "/F")
		hideNativeConsole(killer)
		if err := killer.Run(); err != nil {
			return command.Process.Kill()
		}
		return nil
	}
}

func captureDockerCommand(ctx context.Context, command *exec.Cmd) (CommandResult, error) {
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	result := CommandResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		return result, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.ExitCode = exitErr.ExitCode()
	}
	exitCode := -1
	if command.ProcessState != nil {
		exitCode = command.ProcessState.ExitCode()
	}
	telemetry.RecordCommand(ctx, command.Args, exitCode, result.Stdout, result.Stderr)
	return result, err
}

func localDockerEnvironment() []string {
	env := os.Environ()
	filtered := make([]string, 0, len(env))
	for _, item := range env {
		name := item
		if index := strings.IndexByte(item, '='); index >= 0 {
			name = item[:index]
		}
		switch strings.ToUpper(name) {
		case "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH":
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

type Store struct {
	Dir string
	Now func() time.Time
}

func DefaultDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return "", errors.New(i18n.T("Unable to determine user data directory"))
	}
	return filepath.Join(base, "langbot", "deployment"), nil
}

func ResolveDir(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return DefaultDir()
	}
	path, err := filepath.Abs(filepath.Clean(value))
	if err != nil {
		return "", fmt.Errorf(i18n.T("Failed to resolve deployment directory: %w"), err)
	}
	return filepath.Clean(path), nil
}

func (s Store) Read() (Record, error) {
	if strings.TrimSpace(s.Dir) == "" {
		return Record{}, errors.New(i18n.T("Deployment directory must not be empty"))
	}
	info, err := os.Lstat(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, ErrNotInstalled
	} else if err != nil {
		return Record{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return Record{}, ErrNotManaged
	}
	markerPath := filepath.Join(s.Dir, markerFileName)
	markerInfo, err := os.Lstat(markerPath)
	if err == nil && markerInfo.Mode()&os.ModeSymlink != 0 {
		return Record{}, ErrNotManaged
	}
	marker, err := os.ReadFile(markerPath)
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, ErrNotManaged
	}
	if err != nil || strings.TrimSpace(string(marker)) != managedMarker {
		return Record{}, ErrNotManaged
	}
	recordPath := filepath.Join(s.Dir, recordFileName)
	recordInfo, err := os.Lstat(recordPath)
	if err == nil && recordInfo.Mode()&os.ModeSymlink != 0 {
		return Record{}, ErrCorrupt
	}
	data, err := os.ReadFile(recordPath)
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, ErrCorrupt
	}
	if err != nil {
		return Record{}, err
	}
	var record Record
	if err := yaml.Unmarshal(data, &record); err != nil || record.SchemaVersion != RecordSchemaVersion || record.ManagedBy != managedMarker {
		return Record{}, ErrCorrupt
	}
	if record.Port == 0 {
		record.Port = defaultPort
	}
	if record.Endpoint == "" {
		record.Endpoint = fmt.Sprintf("http://127.0.0.1:%d", record.Port)
	}
	if record.Driver == "" {
		record.Driver = DriverDockerCompose
	}
	if record.Driver != DriverDockerCompose && record.Driver != DriverNativeProcess && record.Driver != DriverNative {
		return Record{}, ErrCorrupt
	}
	if record.PyPIIndexSource == "" && record.Region == "cn" && record.PythonMirror == pythonMirror {
		record.PythonMirror = ""
	}
	return record, nil
}

func (s Store) Write(ctx context.Context, record Record) error {
	if strings.TrimSpace(s.Dir) == "" {
		return errors.New(i18n.T("Deployment directory must not be empty"))
	}
	if record.SchemaVersion == 0 {
		record.SchemaVersion = RecordSchemaVersion
	}
	if record.ManagedBy == "" {
		record.ManagedBy = managedMarker
	}
	if record.SchemaVersion != RecordSchemaVersion || record.ManagedBy != managedMarker {
		return ErrCorrupt
	}
	if record.Port == 0 {
		record.Port = defaultPort
	}
	if record.Endpoint == "" {
		record.Endpoint = fmt.Sprintf("http://127.0.0.1:%d", record.Port)
	}
	if record.Driver == "" {
		record.Driver = DriverDockerCompose
	}
	if record.Driver != DriverDockerCompose && record.Driver != DriverNativeProcess && record.Driver != DriverNative {
		return ErrCorrupt
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	record.UpdatedAt = now().UTC()
	if info, err := os.Lstat(s.Dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return ErrNotManaged
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	markerPath := filepath.Join(s.Dir, markerFileName)
	if markerInfo, err := os.Lstat(markerPath); err == nil {
		if markerInfo.Mode()&os.ModeSymlink != 0 {
			return ErrNotManaged
		}
		marker, readErr := os.ReadFile(markerPath)
		if readErr != nil || strings.TrimSpace(string(marker)) != managedMarker {
			return ErrNotManaged
		}
	} else if errors.Is(err, os.ErrNotExist) {
		entries, readErr := os.ReadDir(s.Dir)
		if readErr != nil {
			return readErr
		}
		if hasUnexpectedEntries(entries) {
			return ErrNotManaged
		}
	} else {
		return err
	}
	lock := flock.New(filepath.Join(s.Dir, ".lock"))
	if ctx == nil {
		ctx = context.Background()
	}
	lockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	locked, err := lock.TryLockContext(lockCtx, 25*time.Millisecond)
	if err != nil || !locked {
		if err == nil {
			err = context.DeadlineExceeded
		}
		return fmt.Errorf(i18n.T("Failed to acquire deployment record lock: %w"), err)
	}
	defer func() { _ = lock.Unlock() }()
	if markerInfo, err := os.Lstat(markerPath); err == nil {
		if markerInfo.Mode()&os.ModeSymlink != 0 {
			return ErrNotManaged
		}
		marker, readErr := os.ReadFile(markerPath)
		if readErr != nil || strings.TrimSpace(string(marker)) != managedMarker {
			return ErrNotManaged
		}
	} else if errors.Is(err, os.ErrNotExist) {
		entries, readErr := os.ReadDir(s.Dir)
		if readErr != nil || hasUnexpectedEntries(entries) {
			if readErr != nil {
				return readErr
			}
			return ErrNotManaged
		}
	} else {
		return err
	}
	if err := os.WriteFile(markerPath, []byte(managedMarker+"\n"), 0o600); err != nil {
		return err
	}
	data, err := yaml.Marshal(record)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.Dir, ".deployment-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(s.Dir, recordFileName)); err != nil {
		return err
	}
	if dirFile, err := os.Open(s.Dir); err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	return nil
}

func hasUnexpectedEntries(entries []os.DirEntry) bool {
	for _, entry := range entries {
		if entry.Name() != ".lock" && entry.Name() != ".operation.lock" {
			return true
		}
	}
	return false
}

func CurrentPlatform() string { return runtime.GOOS + "/" + runtime.GOARCH }
