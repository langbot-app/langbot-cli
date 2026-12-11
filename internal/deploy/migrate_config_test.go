package deploy

import (
	"bytes"
	"testing"
)

func TestMigrationUsesTargetAddress(t *testing.T) {
	config, err := ParseSystemConfig([]byte("api:\n  port: 5300\n  webhook_prefix: http://localhost:5300 # webhook\nbot: [one, two]\n"))
	if err != nil {
		t.Fatal(err)
	}
	target := Record{Port: 15300, Endpoint: "http://localhost:15300"}
	if warning, err := SetMigrationAddress(config, Record{Port: 5300}, target); err != nil || warning != "" {
		t.Fatal(err)
	}
	if config.Node("api.port").Value != "15300" || config.Node("api.webhook_prefix").Value != target.Endpoint {
		t.Fatal("migration retained source address")
	}
	updated, err := config.Bytes()
	if err != nil || !bytes.Contains(updated, []byte("# webhook")) || !bytes.Contains(updated, []byte("bot: [one, two]")) {
		t.Fatal("migration lost unrelated configuration or comments", err)
	}
}

func TestMigrationPreservesPublicWebhook(t *testing.T) {
	config, err := ParseSystemConfig([]byte("api: {webhook_prefix: 'https://bot.example.com'}"))
	if err != nil {
		t.Fatal(err)
	}
	warning, err := SetMigrationAddress(config, Record{Port: 5300}, Record{Port: 15300, Endpoint: "http://localhost:15300"})
	if err != nil || warning == "" || config.Node("api.webhook_prefix").Value != "https://bot.example.com" || config.Node("api.port").Value != "15300" {
		t.Fatal(warning, err)
	}
}

func TestMigrationComposePublishedPort(t *testing.T) {
	for _, fields := range []string{"port: 5300, ", ""} {
		config, err := ParseSystemConfig([]byte("api: {" + fields + "webhook_prefix: 'http://127.0.0.1:5300'}"))
		if err != nil {
			t.Fatal(err)
		}
		target := Record{Port: 38987, Endpoint: "http://127.0.0.1:38987"}
		warning, err := SetMigrationAddress(config, Record{Driver: DriverDockerCompose, Port: 38989}, target)
		if err != nil || warning != "" || config.Node("api.webhook_prefix").Value != target.Endpoint || config.Node("api.port").Value != "38987" {
			t.Fatal(fields, warning, err)
		}
	}
}

func TestMigrationPersistence(t *testing.T) {
	for _, tc := range []struct {
		backend, target string
		reject, warn    bool
	}{{"postgresql", "v1.0.1", true, false}, {"postgresql", "v1.0.0", false, true}, {"sqlite", "v1.0.1", false, false}, {"sqlite", "v0.9.9", true, false}} {
		config, err := ParseSystemConfig([]byte("database: {use: " + tc.backend + ", postgresql: {url: 'unused'}}"))
		if err != nil {
			t.Fatal(err)
		}
		warnings, err := MigrationVersionCheck(config, Record{CoreVersion: "v1.0.0"}, Record{CoreVersion: tc.target}, "desktop")
		if (err != nil) != tc.reject || (len(warnings) > 0) != tc.warn {
			t.Fatal(tc, warnings, err)
		}
	}
}
