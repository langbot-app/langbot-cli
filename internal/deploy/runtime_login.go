package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

var errLoginCleanup = errors.New("cannot manage the previous login service")

// Keep only locally supplied settings needed to find node, the coding agents
// and a private CA. Never copy the shell environment or a credential into a unit.
type loginSettings struct {
	Binary     string
	SearchPath string
	CertFile   string
	CertDir    string
}

func loginRecord(dir string) Record {
	manager := map[string]string{"darwin": "launchd", "linux": "systemd-user", "windows": "schtasks"}[runtime.GOOS]
	return Record{DeploymentID: fmt.Sprintf("runtime-%x", sha256.Sum256([]byte(dir)))[:28], ServiceManager: manager}
}

func loginSettingsPath(dir string) string { return filepath.Join(dir, "login.json") }

func readLoginSettings(dir string) (loginSettings, error) {
	var settings loginSettings
	b, err := privateFile(loginSettingsPath(dir), 128<<10)
	if err != nil {
		return settings, err
	}
	if json.Unmarshal(b, &settings) != nil || !filepath.IsAbs(settings.Binary) {
		return loginSettings{}, errLoginCleanup
	}
	return settings, nil
}

// RuntimeLogin is the service entry point. The account-local profile contains
// the approved paths and the device credential just like runtime connect.
func RuntimeLogin(ctx context.Context, dir, version string) error {
	if !filepath.IsAbs(dir) || filepath.Base(filepath.Dir(dir)) != "paired" {
		return errLoginCleanup
	}
	settings, err := readLoginSettings(dir)
	if err != nil {
		return err
	}
	for key, value := range map[string]string{"LANGBOT_HOME": filepath.Dir(filepath.Dir(dir)), "PATH": settings.SearchPath, "SSL_CERT_FILE": settings.CertFile, "SSL_CERT_DIR": settings.CertDir} {
		if value != "" {
			if err := os.Setenv(key, value); err != nil {
				return err
			}
		}
	}
	_, err = PairedRuntime(ctx, PairOptions{Profile: filepath.Base(dir), Action: "connect", Version: version})
	return err
}

func loginUnit(record Record, binary, dir string) string {
	if record.ServiceManager == "launchd" {
		return `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Label</key><string>` + xmlText(nativeServiceName(record)) + `</string><key>ProgramArguments</key><array><string>` + xmlText(binary) + `</string><string>_runtime-login</string><string>` + xmlText(dir) + `</string></array><key>RunAtLoad</key><true/></dict></plist>`
	}
	// User service managers before systemd 240 do not accept the ":" prefix.
	// A fixed launcher keeps both local paths in argument position. Escape
	// specifiers and environment references before quoting each argument.
	escape := strings.NewReplacer("%", "%%", "$", "$$")
	quote := func(s string) string { return strconv.Quote(escape.Replace(s)) }
	return "[Unit]\nDescription=LangBot Runtime\nAfter=network-online.target\n[Service]\nType=simple\nExecStart=/usr/bin/env -- " + quote(binary) + " _runtime-login " + quote(dir) + "\n[Install]\nWantedBy=default.target\n"
}

func startRuntimeLogin(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	previous, err := readLoginSettings(dir)
	exists := !errors.Is(err, os.ErrNotExist)
	if exists && err != nil {
		return errLoginCleanup
	}
	record := loginRecord(dir)
	binary, err := nativeExecutable()
	if err != nil {
		return err
	}
	if exists && previous.Binary != binary {
		if err := removeRuntimeLogin(ctx, dir); err != nil {
			return errLoginCleanup
		}
		exists = false
	}
	settings := loginSettings{Binary: binary, SearchPath: os.Getenv("PATH"), CertFile: os.Getenv("SSL_CERT_FILE"), CertDir: os.Getenv("SSL_CERT_DIR")}
	cfg, err := json.Marshal(settings)
	if err != nil || len(cfg) > 128<<10 {
		return errors.New("invalid runtime login settings")
	}
	unitPath, err := nativeServicePath(record)
	if err != nil {
		return err
	}
	name := nativeServiceName(record)
	switch record.ServiceManager {
	case "systemd-user", "launchd":
		if record.ServiceManager == "systemd-user" {
			if err = nativeSystemctl(ctx, record, "show", "--property=Version"); err != nil {
				return err
			}
		}
		unit := loginUnit(record, binary, dir)
		if exists {
			if !ownedLoginUnit(unitPath, unit) {
				return errLoginCleanup
			}
		} else {
			if err = os.MkdirAll(filepath.Dir(unitPath), 0700); err != nil {
				return err
			}
			f, err := os.OpenFile(unitPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			_, err = f.WriteString(unit)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				_ = os.Remove(unitPath)
				return err
			}
		}
	case "schtasks":
		if exists {
			if !ownsLoginTask(ctx, name, binary, dir) {
				return errLoginCleanup
			}
		} else {
			line := `"` + binary + `" _runtime-login "` + dir + `"`
			cmd := exec.CommandContext(ctx, "schtasks.exe", "/Create", "/SC", "ONLOGON", "/RL", "LIMITED", "/IT", "/TN", name, "/TR", line)
			if err = cmd.Run(); err != nil {
				return err
			}
		}
	default:
		return errors.New("no login service")
	}
	if err = writeAtomic(loginSettingsPath(dir), cfg, 0600); err != nil {
		if !exists {
			if unitPath != "" {
				_ = os.Remove(unitPath)
			} else {
				_ = exec.CommandContext(ctx, "schtasks.exe", "/Delete", "/F", "/TN", name).Run()
			}
		}
		return err
	}
	switch record.ServiceManager {
	case "systemd-user":
		if err = nativeSystemctl(ctx, record, "daemon-reload"); err == nil {
			err = nativeSystemctl(ctx, record, "enable", "--now", name+".service")
		}
	case "launchd":
		_, err = startLaunchd(ctx, record)
	case "schtasks":
		err = exec.CommandContext(ctx, "schtasks.exe", "/Run", "/TN", name).Run()
	}
	if err == nil {
		wait, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		for wait.Err() == nil {
			if running(dir) {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		err = wait.Err()
	}
	cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if removeRuntimeLogin(cleanup, dir) != nil {
		return errLoginCleanup
	}
	return err
}

func ownedLoginUnit(path, expected string) bool {
	data, err := privateFile(path, 64<<10)
	return err == nil && string(data) == expected
}

func ownsLoginTask(ctx context.Context, name, binary, dir string) bool {
	buf, err := exec.CommandContext(ctx, "schtasks.exe", "/Query", "/TN", name, "/XML").Output()
	if err != nil {
		return false
	}
	if len(buf) > 1 && (buf[1] == 0 || buf[0] == 0xff && buf[1] == 0xfe) {
		words := make([]uint16, len(buf)/2)
		for i := range words {
			words[i] = uint16(buf[i*2]) | uint16(buf[i*2+1])<<8
		}
		buf = []byte(string(utf16.Decode(words)))
	}
	var t struct {
		Exec []struct{ Command, Arguments string } `xml:"Actions>Exec"`
	}
	data := string(buf)
	if _, body, ok := strings.Cut(data, "?>"); ok {
		data = body
	}
	if xml.Unmarshal([]byte(data), &t) != nil || len(t.Exec) != 1 {
		return false
	}
	task := t.Exec[0]
	return strings.EqualFold(strings.Trim(task.Command, `"`), binary) && task.Arguments == `_runtime-login "`+dir+`"`
}

func removeRuntimeLogin(ctx context.Context, dir string) error {
	settings, err := readLoginSettings(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errLoginCleanup
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	record := loginRecord(dir)
	name := nativeServiceName(record)
	unitPath, err := nativeServicePath(record)
	if err != nil {
		return err
	}
	if record.ServiceManager == "schtasks" {
		if !ownsLoginTask(ctx, name, settings.Binary, dir) {
			return errLoginCleanup
		}
		if err = exec.CommandContext(ctx, "schtasks.exe", "/Delete", "/F", "/TN", name).Run(); err != nil {
			return err
		}
	} else {
		if !ownedLoginUnit(unitPath, loginUnit(record, settings.Binary, dir)) {
			return errLoginCleanup
		}
		if record.ServiceManager == "systemd-user" {
			if err = nativeSystemctl(ctx, record, "disable", "--now", name+".service"); err != nil {
				return err
			}
		} else {
			_, target, e := launchdTarget(record)
			if e != nil {
				return e
			}
			if exec.CommandContext(ctx, "launchctl", "print", target).Run() == nil {
				if err = exec.CommandContext(ctx, "launchctl", "bootout", target).Run(); err != nil {
					return err
				}
			}
		}
		if err = os.Remove(unitPath); err != nil {
			return err
		}
		if record.ServiceManager == "systemd-user" {
			_ = nativeSystemctl(ctx, record, "daemon-reload")
		}
	}
	return os.Remove(loginSettingsPath(dir))
}
