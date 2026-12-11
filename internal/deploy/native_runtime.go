package deploy

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/progress"
	"github.com/langbot-app/langbot-cli/internal/telemetry"
)

const UVVersion = "0.9.11"

const pythonGitHub = "https://github.com/astral-sh/python-build-standalone/releases/download"
const pythonMirror = "https://registry.npmmirror.com/-/binary/python-build-standalone"

type UVAsset struct{ Name, SHA256 string }

var UVAssets = map[string]UVAsset{
	"linux/amd64":   {"uv-x86_64-unknown-linux-gnu.tar.gz", "817c0722b437b4b45b9a7e0231616a09db76bab1b8d178ba7a9680c690db19f0"},
	"linux/arm64":   {"uv-aarch64-unknown-linux-gnu.tar.gz", "b695e1796449ea85f967b749f87283678ce284e2c042b4b6fa51fa36ec06f47c"},
	"darwin/amd64":  {"uv-x86_64-apple-darwin.tar.gz", "14236594b4edbd90929d845766a41a1d4e51d530c9ebbedfb3d93688661f142c"},
	"darwin/arm64":  {"uv-aarch64-apple-darwin.tar.gz", "594d9f4cfbd21d5a2f34b0352bf423066a9dab1733c90b5d40e3e227506deb03"},
	"windows/amd64": {"uv-x86_64-pc-windows-msvc.zip", "45a3ff2a68c246ed9fd2d9df032496c1beebe480357f356ac25d2cb144884c30"},
	"windows/arm64": {"uv-aarch64-pc-windows-msvc.zip", "04964328f8e8a4e868153f65a29a927c5d3d8f16c343686bbab5147c72858903"},
}

var (
	uvGitHubBase           = "https://github.com/astral-sh/uv/releases/download"
	uvMirrorBase           = "https://download.langbot.app/tools/uv"
	uvDownloadStallTimeout = 60 * time.Second
	uvDownloadMaxDuration  = 15 * time.Minute
)

func EnsureUV(ctx context.Context, tools string, out io.Writer) (string, error) {
	return ensureUV(ctx, tools, out, detectSourceProxy(ctx, out))
}

func ensureUV(ctx context.Context, tools string, out io.Writer, proxy sourceProxy) (string, error) {
	asset, ok := UVAssets[CurrentPlatform()]
	if !ok {
		return "", fmt.Errorf(i18n.T("unsupported platform %s"), CurrentPlatform())
	}
	dir := filepath.Join(tools, "uv", UVVersion)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	lock := flock.New(filepath.Join(dir, ".lock"))
	locked, err := lock.TryLockContext(ctx, 100*time.Millisecond)
	if err != nil || !locked {
		if err == nil {
			err = context.DeadlineExceeded
		}
		return "", fmt.Errorf(i18n.T("uv lock: %w"), err)
	}
	defer lock.Unlock()
	name := "uv"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	target := filepath.Join(dir, name)
	if regularFile(target) {
		return target, nil
	}
	// A whole-request deadline cut off slow but steady links (CN users on the
	// mirror took >3 minutes for the ~20 MB archive); only give up on a stall,
	// with a generous cap per source.
	client := proxy.client(&http.Client{Timeout: uvDownloadMaxDuration})
	defer client.CloseIdleConnections()
	var archive []byte
	addresses := []string{
		uvGitHubBase + "/" + UVVersion + "/" + asset.Name,
		uvMirrorBase + "/" + UVVersion + "/" + asset.Name,
	}
	addresses = rankedAssets(ctx, client, addresses, "uv", out)
	var failures []error
	for _, address := range addresses {
		fmt.Fprintln(out, i18n.Human("Downloading"), address)
		archive, err = FetchWithStallTimeout(ctx, client, address, 100<<20, uvDownloadStallTimeout)
		if err == nil {
			sum := sha256.Sum256(archive)
			if hex.EncodeToString(sum[:]) == asset.SHA256 {
				break
			}
			err = fmt.Errorf("%s: %s", address, i18n.T("uv checksum mismatch"))
		}
		failures = append(failures, err)
		if ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		// Report every source: the primary source's failure used to be
		// overwritten by the fallback's, hiding why the mirror failed.
		return "", errors.Join(failures...)
	}
	binary, err := extractUV(archive, asset.Name, name)
	if err != nil {
		return "", err
	}
	return target, writeAtomic(target, binary, 0o700)
}

func extractUV(data []byte, asset, name string) ([]byte, error) {
	if strings.HasSuffix(asset, ".zip") {
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, entry := range archive.File {
			if filepath.Base(entry.Name) != name {
				continue
			}
			reader, err := entry.Open()
			if err != nil {
				return nil, err
			}
			defer reader.Close()
			return io.ReadAll(io.LimitReader(reader, 100<<20))
		}
	} else {
		reader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		archive := tar.NewReader(reader)
		for {
			entry, err := archive.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			if filepath.Base(entry.Name) == name && entry.Typeflag == tar.TypeReg {
				return io.ReadAll(io.LimitReader(archive, 100<<20))
			}
		}
	}
	return nil, errors.New(i18n.T("uv executable absent from archive"))
}

func NativePython(dir, version string) string {
	venv := filepath.Join(dir, "venvs", version)
	if runtime.GOOS == "windows" {
		return filepath.Join(venv, "Scripts", "python.exe")
	}
	return filepath.Join(venv, "bin", "python")
}

func NativeEnvironment(record Record) []string {
	env := map[string]string{}
	direct := systemProxyOff()
	for _, item := range os.Environ() {
		name, value, _ := strings.Cut(item, "=")
		if direct && proxyVariable(name) {
			continue
		}
		if runtime.GOOS == "windows" {
			name = strings.ToUpper(name)
		}
		env[name] = value
	}
	// lbctl may be launched from another Python application's shell (agents,
	// activated virtualenvs). Its PYTHONPATH/PYTHONHOME would make the LangBot
	// venv import that application's packages and crash at startup.
	for _, name := range []string{"PYTHONPATH", "PYTHONHOME", "__PYVENV_LAUNCHER__"} {
		delete(env, name)
	}
	env["UV_PYTHON_INSTALL_DIR"] = filepath.Join(record.ToolsDir, "python")
	env["UV_PYTHON_PREFERENCE"] = "only-managed"
	env["UV_CACHE_DIR"] = filepath.Join(record.ToolsDir, "cache")
	// uv's default 30s read timeout aborts large wheels (litellm, chromadb,
	// numpy) on slow or congested links mid-install. Allow more headroom
	// unless the user configured their own value.
	if env["UV_HTTP_TIMEOUT"] == "" {
		env["UV_HTTP_TIMEOUT"] = "120"
	}
	env["LANGBOT_DATA_ROOT"] = record.DataDir
	env["LANGBOT_PLUGIN_PYPI_INDEX_URL"] = record.PyPIIndex
	env["API__PORT"] = fmt.Sprint(record.Port)
	// Core >= 4.11.5 launches its stdio Plugin Runtime on the port named by
	// plugin.display_plugin_debug_url, which lets a second native instance
	// leave 5401 to the first one.
	if port := NativePluginDebugPort(record); port != DefaultPluginDebugPort {
		env["PLUGIN__DISPLAY_PLUGIN_DEBUG_URL"] = fmt.Sprintf("ws://localhost:%d/plugin/debug/ws", port)
	}
	// Native deployments may themselves run inside a container (CI, devcontainers,
	// NAS images) where /.dockerenv exists. Tell Core explicitly that this is not
	// the Docker Compose layout so it launches its own Plugin Runtime and Box
	// instead of dialing langbot_plugin_runtime/langbot_box. Older Core ignores it.
	env["DOCKER_ENV"] = "false"
	if _, err := os.Stat(filepath.Join(record.DataDir, "config.yaml")); os.IsNotExist(err) {
		env["API__WEBHOOK_PREFIX"] = record.Endpoint
	}
	venv := filepath.Join(filepath.Dir(record.DataDir), "venvs", record.CoreVersion)
	env["VIRTUAL_ENV"] = venv
	env["PATH"] = filepath.Dir(NativePython(filepath.Dir(record.DataDir), record.CoreVersion)) + string(os.PathListSeparator) + env["PATH"]
	env["PYTHONUNBUFFERED"] = "1"
	env["PYTHONIOENCODING"] = "utf-8"
	env["PYTHONUTF8"] = "1"
	if record.PythonMirror != "" {
		env["UV_PYTHON_INSTALL_MIRROR"] = record.PythonMirror
	}
	result := make([]string, 0, len(env))
	for name, value := range env {
		result = append(result, name+"="+value)
	}
	return result
}

type NativePortError struct {
	Port    int
	Message string
}

func (err *NativePortError) Error() string { return err.Message }

const (
	DefaultPluginDebugPort = 5401
	nativeBoxRelayPort     = 5410
	// First Core whose stdio Plugin Runtime follows display_plugin_debug_url.
	nativeDebugPortMinCore = "v4.11.5"
)

// NativePluginDebugPort returns the Plugin Runtime debug port of a native record.
func NativePluginDebugPort(record Record) int {
	if record.NativeDebugPort > 0 {
		return record.NativeDebugPort
	}
	return DefaultPluginDebugPort
}

// ValidateNativeDebugPort rejects a custom debug port on Core that cannot use it.
func ValidateNativeDebugPort(record Record) error {
	port := NativePluginDebugPort(record)
	if port == DefaultPluginDebugPort {
		return nil
	}
	if port < 1 || port > 65535 {
		return errors.New(i18n.T("Host ports must be 1-65535; plugin-debug-port accepts 0 to disable publishing"))
	}
	if order, err := CompareReleaseVersions(record.CoreVersion, nativeDebugPortMinCore); err == nil && order < 0 {
		return fmt.Errorf(i18n.T("native --plugin-debug-port requires Core %s or later"), nativeDebugPortMinCore)
	}
	return nil
}

// nativeSharesBoxRelay reports whether the instance opted into running next
// to another native instance. Core binds the Box relay on 5410 without a way
// to move it in stdio mode; when 5410 is taken it keeps running and only
// stdio MCP servers inside Box lose their relay, so a busy 5410 is a warning
// instead of a hard failure for such instances.
func nativeSharesBoxRelay(record Record) bool {
	return NativePluginDebugPort(record) != DefaultPluginDebugPort
}

// NativeBoxRelayWarning describes a busy Box relay port that CheckNativePorts tolerated.
func NativeBoxRelayWarning(record Record) string {
	if !nativeSharesBoxRelay(record) {
		return ""
	}
	if err := probeNativePort(nativeBoxRelayPort); err != nil {
		return fmt.Sprintf(i18n.T("Box port %d is in use by another service; this instance runs without it and stdio MCP servers in Box are unavailable"), nativeBoxRelayPort)
	}
	return ""
}

func CheckNativePorts(record Record) error {
	ports := []struct {
		name string
		port int
	}{{"HTTP", record.Port}, {i18n.T("Plugin Runtime debug"), NativePluginDebugPort(record)}, {"Box", nativeBoxRelayPort}}
	seen := map[int]string{}
	for _, item := range ports {
		if item.port != 0 {
			if other, exists := seen[item.port]; exists {
				return &NativePortError{Port: item.port, Message: fmt.Sprintf(i18n.T("%s port %d conflicts with %s; change the HTTP port with --port"), item.name, item.port, other)}
			}
			seen[item.port] = item.name
		}
		if err := probeNativePort(item.port); err != nil {
			if item.port == nativeBoxRelayPort && nativeSharesBoxRelay(record) {
				continue
			}
			advice := i18n.T("Stop the conflicting service, or change the HTTP port with --port")
			if item.port == DefaultPluginDebugPort || item.port == nativeBoxRelayPort {
				advice = i18n.T("Core 4.11.x native deployments require exclusive ports 5401 and 5410; stop conflicting services or use Docker for multiple instances")
			} else if item.port == NativePluginDebugPort(record) {
				advice = i18n.T("Stop the conflicting service, or choose another --plugin-debug-port")
			}
			return &NativePortError{Port: item.port, Message: fmt.Sprintf(i18n.T("%s port %d is unavailable: %v; %s"), item.name, item.port, err, advice)}
		}
	}
	return nil
}

func probeNativePort(port int) error {
	for _, host := range []string{"127.0.0.1", "::1"} {
		connection, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), 300*time.Millisecond)
		if err == nil {
			connection.Close()
			return fmt.Errorf(i18n.T("port %d is already accepting connections on %s"), port, host)
		}
	}
	for _, host := range []string{"127.0.0.1", ""} {
		listener, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
		if err != nil {
			return err
		}
		listener.Close()
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("0.0.0.0", fmt.Sprint(port)))
	if err != nil {
		return err
	}
	listener.Close()
	return nil
}

func PrepareNative(ctx context.Context, dir string, record *Record, out io.Writer) error {
	if !releaseVersionPattern.MatchString(record.CoreVersion) {
		return errors.New(i18n.T("invalid stable version"))
	}
	for _, extra := range record.Extras {
		if extra != "seekdb" && extra != "milvus" && extra != "valkey" {
			return fmt.Errorf(i18n.T("unsupported extra %s"), extra)
		}
	}
	telemetry.SetStep(ctx, "download_uv")
	proxy := detectSourceProxy(ctx, out)
	uv, err := ensureUV(ctx, record.ToolsDir, out, proxy)
	if err != nil {
		return err
	}
	telemetry.SetTools(ctx, uv, NativePython(dir, record.CoreVersion))
	var lastOutput string
	runtimeRecord := *record
	run := func(args ...string) error {
		for _, arg := range args {
			telemetry.RecordSource(ctx, arg)
		}
		command := exec.CommandContext(ctx, uv, args...)
		command.Env = proxy.childEnv(NativeEnvironment(runtimeRecord), append([]string{runtimeRecord.PythonMirror}, args...)...)
		// uv reads [tool.uv] from the nearest pyproject.toml/uv.toml above its
		// working directory. Run it from the tools directory so a project the
		// user happens to be in cannot constrain LangBot's dependencies, while
		// user-level uv settings still apply.
		command.Dir = record.ToolsDir
		var err error
		lastOutput, err = runNativeCommand(ctx, command, out)
		if err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("%w: %w", ctx.Err(), err)
			}
			return fmt.Errorf("%w: %w", ErrNativeDependency, err)
		}
		return err
	}
	telemetry.SetStep(ctx, "install_python")
	pythonSource := record.PythonMirror
	if pythonSource == "" {
		pythonSource = os.Getenv("UV_PYTHON_INSTALL_MIRROR")
	}
	pythonSources := []string{pythonSource}
	if pythonSource == "" {
		const asset = "/20251120/cpython-3.12.12%2B20251120-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz"
		client := proxy.client(nil)
		defer client.CloseIdleConnections()
		pythonSources = rankedAssets(ctx, client, []string{pythonGitHub + asset, pythonMirror + asset}, "Python", out)
		for index, address := range pythonSources {
			pythonSources[index] = strings.TrimSuffix(address, asset)
		}
	}
	if err := installPython(ctx, pythonSources, func(source string) error {
		runtimeRecord.PythonMirror = source
		if source == pythonGitHub && pythonSource == "" {
			runtimeRecord.PythonMirror = ""
		}
		telemetry.RecordSource(ctx, source)
		return run("python", "install", "3.12")
	}); err != nil {
		return err
	}
	venv := filepath.Join(dir, "venvs", record.CoreVersion)
	telemetry.SetStep(ctx, "create_venv")
	if err := run("venv", "--allow-existing", "--python", "3.12", venv); err != nil {
		return err
	}
	packageName := "langbot"
	if len(record.Extras) > 0 {
		packageName += "[" + strings.Join(record.Extras, ",") + "]"
	}
	packageName += "==" + strings.TrimPrefix(record.CoreVersion, "v")
	indexes := selectPackageIndex(ctx, nil, &proxy, record, record.CoreVersion, out)
	var primaryErr error
	missingWheelIndex := ""
	// Packages whose newest release had to be built from source and failed
	// (typically because it ships no wheel for this OS/arch/libc). They are
	// resolved from wheels only, which makes uv pick an older compatible release.
	var onlyBinary []string
	var buildErr error
	buildPackage := ""
	pipInstall := func(index, target string) error {
		args := []string{"pip", "install", "--python", NativePython(dir, record.CoreVersion), "--index-url", index}
		for _, name := range onlyBinary {
			args = append(args, "--only-binary", name)
		}
		return run(append(args, target)...)
	}
	for _, index := range indexes {
		telemetry.SetStep(ctx, "install_package")
		for attempt := 0; attempt < nativeLockAttempts; attempt++ {
			fmt.Fprintln(out, i18n.Human("Installing"), packageName, i18n.Human("from"), index)
			err = pipInstall(index, packageName)
			if err == nil {
				if index != record.PyPIIndex {
					message := fmt.Sprintf(i18n.Human("Selected PyPI index: %s"), index)
					fmt.Fprintln(out, message)
					progress.Info(ctx, []string{message})
				}
				record.PyPIIndex = index
				return nil
			}
			if ctx.Err() != nil {
				return err
			}
			if name := failedSourceBuild(lastOutput); name != "" && !slices.Contains(onlyBinary, name) && len(onlyBinary) < maxWheelFallbacks {
				// Keep the latest one: if no release of it has a wheel either,
				// it is the package that blocks the install.
				buildErr, buildPackage = err, name
				onlyBinary = append(onlyBinary, name)
				fmt.Fprintf(out, i18n.Human("%s could not be built from source; retrying with a prebuilt wheel")+"\n", name)
				attempt-- // not a file-lock retry; bounded by maxWheelFallbacks
				continue
			}
			if attempt+1 >= nativeLockAttempts || !transientFileLock(lastOutput) {
				break
			}
			// Windows antivirus/indexer briefly locks freshly unpacked files
			// ("Access is denied", os error 5); the same index usually succeeds on retry.
			// A scanner can lock a different file each time, so retry more than
			// once with a growing pause.
			fmt.Fprintln(out, i18n.Human("Files were temporarily locked; retrying"))
			select {
			case <-ctx.Done():
				return err
			case <-time.After(nativeRetryDelay << attempt):
			}
		}
		if transientFileLock(lastOutput) {
			return err
		}
		if buildErr != nil && (failedSourceBuild(lastOutput) != "" || noUsableWheelPattern.MatchString(lastOutput)) {
			// Another index serves the same files; report the build failure
			// (it names the missing compiler) with what to do about it.
			// Unrelated final errors (e.g. network) fall through to other indexes.
			return fmt.Errorf("%w\n%s", buildErr, fmt.Sprintf(i18n.T("%s has no prebuilt wheel for this system and building it from source failed (it may need a Rust or C compiler). Install the build tools and rerun, or use --driver docker"), buildPackage))
		}
		if missingWheelIndex == "" && missingLangBotVersion(lastOutput) {
			missingWheelIndex = index
		}
		if primaryErr == nil {
			primaryErr = err
		}
	}
	if record.PyPIIndexSource == "explicit" || missingWheelIndex == "" {
		// Report the configured index's failure; a fallback mirror's error
		// (e.g. a 403 from a secondary mirror) would hide the real cause.
		if primaryErr != nil {
			return primaryErr
		}
		return err
	}
	metadata, fetchErr := Fetch(ctx, &http.Client{Timeout: 15 * time.Second}, "https://pypi.org/pypi/langbot/"+strings.TrimPrefix(record.CoreVersion, "v")+"/json", 2<<20)
	if fetchErr != nil {
		return err
	}
	wheel, wheelErr := langbotWheel(metadata)
	if wheelErr != nil {
		return wheelErr
	}
	if len(record.Extras) > 0 {
		wheel += "[" + strings.Join(record.Extras, ",") + "]"
	}
	fmt.Fprintln(out, i18n.Human("Retrying LangBot wheel from PyPI; dependencies use"), missingWheelIndex)
	if err := pipInstall(missingWheelIndex, wheel); err != nil {
		return err
	}
	record.PyPIIndex = missingWheelIndex
	return nil
}

var nativeRetryDelay = 3 * time.Second

func installPython(ctx context.Context, sources []string, install func(string) error) error {
	var failures []error
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := install(source); err == nil {
			return nil
		} else {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

const nativeLockAttempts = 4

// transientFileLock recognizes Windows errors caused by a scanner holding a
// freshly written file. 110 / -2147024786 (ERROR_OPEN_FAILED) is what uv reports
// when a console-script launcher .exe is held while its resources are updated.
func transientFileLock(output string) bool {
	lower := strings.ToLower(output)
	for _, marker := range []string{"os error 5)", "os error -2147024891", "os error -2147024864)", "os error -2147024786)", "os error 110)", "access is denied", "being used by another process", "os error 32)"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// maxWheelFallbacks bounds how many packages are switched to wheel-only
// resolution before the install gives up.
const maxWheelFallbacks = 8

var (
	sourceBuildFailurePattern = regexp.MustCompile("Failed to (?:download and )?build `([A-Za-z0-9][A-Za-z0-9._-]*)(?:==|@| |`)")
	// The build log is long, so the captured output tail often keeps only uv's
	// closing "help: `pkg` (v1.0) was included because ..." line.
	buildProblemPattern    = regexp.MustCompile(`build\s+(?:environment|backend)`)
	noUsableWheelPattern   = regexp.MustCompile(`no\s+usable\s+wheels|Wheels\s+are\s+required\s+for`)
	includedPackagePattern = regexp.MustCompile("help: `([A-Za-z0-9][A-Za-z0-9._-]*)` \\(v[^)]*\\) was included because")
)

// failedSourceBuild returns the package uv failed to build from a source
// distribution, e.g. "Failed to build `bcrypt==5.1.0`" when a new release
// dropped the wheel for this platform and no compiler is installed.
func failedSourceBuild(output string) string {
	match := sourceBuildFailurePattern.FindStringSubmatch(output)
	if match == nil && buildProblemPattern.MatchString(output) {
		match = includedPackagePattern.FindStringSubmatch(output)
	}
	if match == nil {
		return ""
	}
	name := strings.ToLower(match[1])
	if name == "langbot" {
		return ""
	}
	return name
}

func missingLangBotVersion(output string) bool {
	return strings.Contains(output, "there is no version of langbot") || strings.Contains(output, "langbot was not found in the package registry")
}

func langbotWheel(data []byte) (string, error) {
	var payload struct {
		URLs []struct {
			URL  string `json:"url"`
			Type string `json:"packagetype"`
		} `json:"urls"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", err
	}
	for _, file := range payload.URLs {
		if file.Type == "bdist_wheel" && strings.HasPrefix(file.URL, "https://files.pythonhosted.org/") {
			return file.URL, nil
		}
	}
	return "", errors.New(i18n.T("LangBot wheel not found on PyPI"))
}
