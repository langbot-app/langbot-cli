package deploy

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/langbot-app/langbot-cli/internal/i18n"
)

// LangBot depends on onnxruntime (through chromadb), which publishes no musl
// wheels and, for CPython 3.12, none that work below glibc 2.27.
const minGlibcMajor, minGlibcMinor = 2, 27

var glibcVersionPattern = regexp.MustCompile(`(?i)(?:glibc|gnu libc)\D*(\d+)\.(\d+)`)

// CheckNativeLibc rejects Linux systems on which a native install cannot
// succeed. Systems it cannot identify are allowed to proceed.
func CheckNativeLibc(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// musl's ldd prints its banner to stderr and exits non-zero.
	ldd, _ := exec.CommandContext(ctx, "ldd", "--version").CombinedOutput()
	getconf, _ := exec.CommandContext(ctx, "getconf", "GNU_LIBC_VERSION").Output()
	return nativeLibcProblem(string(getconf), string(ldd))
}

func nativeLibcProblem(getconf, ldd string) error {
	if match := glibcVersionPattern.FindStringSubmatch(getconf); match != nil {
		major, _ := strconv.Atoi(match[1])
		minor, _ := strconv.Atoi(match[2])
		if major < minGlibcMajor || major == minGlibcMajor && minor < minGlibcMinor {
			return fmt.Errorf(i18n.T("native deployment requires glibc %d.%d or newer, but this system has %d.%d; use --driver docker"), minGlibcMajor, minGlibcMinor, major, minor)
		}
		return nil
	}
	if strings.Contains(strings.ToLower(ldd), "musl libc") {
		return errors.New(i18n.T("native deployment does not support musl-based systems such as Alpine; use --driver docker"))
	}
	return nil
}
