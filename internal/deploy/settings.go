package deploy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	"github.com/langbot-app/langbot-cli/internal/i18n"
)

var instanceNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func Home() (string, error) {
	if value := os.Getenv("LANGBOT_HOME"); value != "" {
		return filepath.Abs(value)
	}
	if runtime.GOOS == "windows" {
		base, err := os.UserCacheDir()
		return filepath.Join(base, "LangBot"), err
	}
	if currentUserIsRoot() {
		return "/opt/langbot", nil
	}
	base, err := os.UserHomeDir()
	return filepath.Join(base, ".langbot"), err
}

func InstanceDir(name string) (string, error) {
	if !instanceNamePattern.MatchString(name) {
		return "", fmt.Errorf(i18n.T("invalid instance name: %s"), name)
	}
	base, err := Home()
	return filepath.Join(base, "instances", name), err
}

func ResolveRegion(region string) (string, error) {
	if region == "" || region == "auto" {
		region = os.Getenv("LANGBOT_REGION")
	}
	if region != "" && region != "auto" {
		if region != "cn" && region != "global" {
			return "", errors.New(i18n.T("region must be auto, cn or global"))
		}
		return region, nil
	}
	return "auto", nil
}

func SetInstallDefaults(record *Record) {
	if record.PyPIIndex == "" {
		record.PyPIIndex = packageIndexes[0]
		record.PyPIIndexSource = "auto"
	} else {
		record.PyPIIndexSource = "explicit"
	}
	if record.ImageRepository == "" {
		record.ImageRepository = DefaultImageRepository
	}
}

func (record *Record) ApplyUpgradeIndexOverride() {
	if index := os.Getenv("LANGBOT_PYPI_INDEX"); index != "" {
		record.PyPIIndex, record.PyPIIndexSource = index, "explicit"
	}
}

func ImageRepository(record Record) string {
	if record.ImageRepository != "" {
		return record.ImageRepository
	}
	return DefaultImageRepository
}
