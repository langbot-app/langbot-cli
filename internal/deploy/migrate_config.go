package deploy

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

func SetMigrationAddress(config *SystemConfig, source, target Record) (string, error) {
	configPort := strconv.Itoa(defaultPort)
	if port := config.Node("api.port"); port != nil {
		configPort = port.Value
	}
	if err := config.Set("api.port", strconv.Itoa(target.Port)); err != nil {
		return "", err
	}
	prefix := config.Node("api.webhook_prefix")
	if prefix != nil {
		for _, host := range []string{"localhost", "127.0.0.1", "[::1]"} {
			base := "http://" + host + ":"
			address := strings.TrimSuffix(prefix.Value, "/")
			if strings.EqualFold(address, base+strconv.Itoa(source.Port)) || strings.EqualFold(address, base+configPort) {
				return "", config.Set("api.webhook_prefix", target.Endpoint)
			}
		}
		return i18n.T("Custom webhook prefix preserved; verify that the reverse proxy points to the target port."), nil
	}
	return "", config.Set("api.webhook_prefix", target.Endpoint)
}

func MigrationVersionCheck(config *SystemConfig, source, target Record, targetDir string) ([]string, error) {
	order, err := CompareReleaseVersions(source.CoreVersion, target.CoreVersion)
	if err != nil {
		return nil, result.New("precondition", err.Error())
	}
	backend := config.Node("database.use")
	if backend != nil && backend.Value != "sqlite" {
		if order != 0 {
			return nil, result.New("precondition", i18n.T("Back up the external database and align both Core versions before retrying, or migrate from a SQLite source."))
		}
		return []string{i18n.T("External database is not copied. Both instances share it; keep the source stopped and do not run both instances together.")}, nil
	}
	if order > 0 {
		return nil, result.New("precondition", fmt.Sprintf(i18n.T("Upgrade the target first: lbctl upgrade --dir %q"), targetDir))
	}
	return []string{}, nil
}
