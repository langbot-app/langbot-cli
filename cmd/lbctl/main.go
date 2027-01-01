package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/langbot-app/langbot-cli/internal/command"
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/telemetry"
)

var (
	version   = "dev"
	commit    = "unknown"
	buildDate = "unknown"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	if command.RunEnvironment(os.LookupEnv) {
		code := command.ExecuteRun(ctx, os.Args[1:], command.Dependencies{In: os.Stdin, Out: os.Stdout, Err: os.Stderr, LookupEnv: os.LookupEnv, Version: version, Commit: commit, BuildDate: buildDate})
		stop()
		os.Exit(code)
	}
	if len(os.Args) == 2 && os.Args[1] == "_update-check" {
		_ = deploy.RefreshUpdateCache(ctx)
		stop()
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "_runtime-login" {
		err := deploy.RuntimeLogin(ctx, os.Args[2], version)
		stop()
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "_native-run" {
		err := deploy.NativeServe(ctx, os.Args[2], version)
		stop()
		if err != nil {
			os.Exit(1)
		}
		return
	}
	reporter := telemetry.New(telemetry.Options{Version: version})
	home, _ := os.UserHomeDir()
	code := command.Execute(ctx, os.Args[1:], command.Dependencies{
		NoticeHome: home,
		Telemetry:  reporter,
		In:         os.Stdin, Out: os.Stdout, Err: os.Stderr,
		LookupEnv: os.LookupEnv,
		Version:   version, Commit: commit, BuildDate: buildDate,
	})
	reporter.Close()
	stop()
	os.Exit(code)
}
