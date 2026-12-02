package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/progress"
	"github.com/langbot-app/langbot-cli/internal/telemetry"
)

func (s *Service) deploymentContext(ctx context.Context, record deploy.Record, dir string) {
	telemetry.SetDirectory(ctx, dir)
	uv := "uv"
	if os.PathSeparator == '\\' {
		uv += ".exe"
	}
	if record.Driver == deploy.DriverNative {
		telemetry.SetTools(ctx, filepath.Join(record.ToolsDir, "uv", deploy.UVVersion, uv), deploy.NativePython(dir, record.CoreVersion))
	}
	driver := record.Driver
	if driver == "native" {
		driver = i18n.Human("Native")
	} else if driver == "docker_compose" {
		driver = "Docker"
	}
	progress.Info(ctx, []string{fmt.Sprintf("lbctl %s · LangBot %s · %s", s.deps.Version, record.CoreVersion, driver), fmt.Sprintf(i18n.Human("Instance %s · %s · Port %d"), record.Name, dir, record.Port)})
}
