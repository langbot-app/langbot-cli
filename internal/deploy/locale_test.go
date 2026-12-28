package deploy

import (
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"os"
	"os/exec"
	"testing"
)

func TestMain(tests *testing.M) {
	// A detached start runs this test binary; hand the supervisor over to a built lbctl.
	if binary := os.Getenv("LBCTL_LAUNCHD_BINARY"); binary != "" && len(os.Args) == 3 && os.Args[1] == "_native-run" {
		if err := exec.Command(binary, os.Args[1:]...).Run(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	i18n.Configure(i18n.Chinese, true)
	os.Exit(tests.Run())
}
