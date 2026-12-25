package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/config"
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/result"
)

// bindingServer maps each API key to a Workspace and lists member Workspaces.
func bindingServer(t *testing.T, members string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/system/context":
			fmt.Fprintf(w, `{"code":0,"data":{"instance_uuid":"instance-a","workspace_uuid":%q,"api_key_id":"key-a","permissions":["resource.manage","resource.view"]}}`, r.Header.Get("X-API-Key"))
		case "/api/v1/system/capabilities":
			fmt.Fprint(w, `{"code":0,"data":{"schema_version":1,"operations":{"operation.invoke":{"supported":true},"bot.create":{"supported":true},"bot.get":{"supported":true}}}}`)
		case "/api/v1/workspaces":
			fmt.Fprintf(w, `{"code":0,"data":{"workspaces":[%s]}}`, members)
		case "/api/v1/workspaces/current":
			fmt.Fprint(w, `{"code":0,"data":{"workspace":{"uuid":"workspace-a"},"permissions":["resource.manage","resource.view"]}}`)
		case "/api/v1/operations":
			fmt.Fprint(w, `{"code":0,"data":{"operations":[{"id":"bot.create"},{"id":"bot.get"}]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func bindingService(t *testing.T, env map[string]string) (*Service, config.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	return New(Dependencies{
		LookupEnv:         func(name string) (string, bool) { value, ok := env[name]; return value, ok },
		DefaultConfigPath: func() (string, error) { return path, nil },
	}), config.Store{Path: path}
}

func savedBinding(t *testing.T, store config.Store, name string) string {
	t.Helper()
	file, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return file.Contexts[name].ExpectedWorkspaceUUID
}

func TestFirstWriteBindsWorkspaceOnceAndCatchesAnotherKey(t *testing.T) {
	server := bindingServer(t, "")
	env := map[string]string{"KEY": "workspace-a"}
	service, store := bindingService(t, env)
	if _, err := service.ContextAdd("team", server.URL, "KEY", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.WritePreflight(t.Context(), "bot.create", CheckOptions{}); err != nil {
		t.Fatalf("first write = %v", err)
	}
	if got := savedBinding(t, store, "team"); got != "workspace-a" {
		t.Fatalf("saved binding = %q", got)
	}
	env["KEY"] = "workspace-b"
	if _, err := service.WritePreflight(t.Context(), "bot.create", CheckOptions{}); result.AsError(err).Type != "target_mismatch" {
		t.Fatalf("key for another Workspace = %v", err)
	}
}

func TestOneOffKeyDoesNotSaveBinding(t *testing.T) {
	server := bindingServer(t, "")
	service, store := bindingService(t, map[string]string{"KEY": "workspace-a", "LANGBOT_API_KEY": "workspace-b"})
	if _, err := service.ContextAdd("team", server.URL, "KEY", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.WritePreflight(t.Context(), "bot.create", CheckOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := savedBinding(t, store, "team"); got != "" {
		t.Fatalf("one-off key saved binding %q", got)
	}
}

func TestWriteWithEndpointAndKeyNeedsNoContext(t *testing.T) {
	server := bindingServer(t, "")
	service, store := bindingService(t, map[string]string{"LANGBOT_API_KEY": "workspace-a"})
	options := CheckOptions{Endpoint: server.URL, EndpointSet: true}
	if _, err := service.WritePreflight(t.Context(), "bot.create", options); err != nil {
		t.Fatalf("endpoint write = %v", err)
	}
	session, err := service.OpenOperations(t.Context(), options, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Authorize(map[string]any{"risk": "write", "permission": "resource.manage"}); err != nil {
		t.Fatalf("endpoint operation = %v", err)
	}
	if file, err := store.Load(); err != nil || len(file.Contexts) != 0 {
		t.Fatalf("one-off endpoint was saved: %+v %v", file, err)
	}
}

func TestEndpointWriteNeverReusesSavedKey(t *testing.T) {
	server := bindingServer(t, "")
	service, _ := bindingService(t, map[string]string{"KEY": "workspace-a"})
	if _, err := service.ContextAdd("team", "http://saved.example.test", "KEY", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.WritePreflight(t.Context(), "bot.create", CheckOptions{Endpoint: server.URL, EndpointSet: true}); result.AsError(err).Kind != "auth" {
		t.Fatalf("saved key reused for another endpoint: %v", err)
	}
}

func TestMemberWriteSelectsOnlyWorkspace(t *testing.T) {
	one := `{"uuid":"workspace-a","name":"A"}`
	for _, test := range []struct {
		name, members, reason, saved string
	}{
		{"single", one, "", "workspace-a"},
		{"several", one + `,{"uuid":"workspace-b","name":"B"}`, "workspace_unbound", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := bindingServer(t, test.members)
			service, store := bindingService(t, nil)
			conn, err := service.AuthConnection(CheckOptions{Endpoint: server.URL, EndpointSet: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := service.SaveMemberToken(t.Context(), conn, "token"); err != nil {
				t.Fatal(err)
			}
			if !service.PrefersMember(CheckOptions{}) {
				t.Fatal("login without an API key must be used by default")
			}
			session, err := service.OpenOperations(config.AsMember(t.Context()), CheckOptions{}, false)
			if err != nil {
				t.Fatal(err)
			}
			err = session.Authorize(map[string]any{"risk": "write"})
			if (err == nil) != (test.reason == "") || err != nil && result.AsError(err).Reason != test.reason {
				t.Fatalf("Authorize() = %v", err)
			}
			if test.saved != "" && session.Target.WorkspaceUUID != test.saved {
				t.Fatalf("target Workspace = %q", session.Target.WorkspaceUUID)
			}
			if got := savedBinding(t, store, conn.Context); got != test.saved {
				t.Fatalf("saved binding = %q", got)
			}
		})
	}
}

func TestLoginSavesURLOnceAndSelectsIt(t *testing.T) {
	service, store := bindingService(t, nil)
	if _, err := service.ContextAdd("other", "http://other.example.test", "KEY", "", ""); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		conn, err := service.AuthConnection(CheckOptions{Endpoint: "http://10.0.0.8:5300/", EndpointSet: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := service.SaveMemberToken(t.Context(), conn, "token"); err != nil {
			t.Fatal(err)
		}
	}
	file, err := store.Load()
	if err != nil || len(file.Contexts) != 2 || file.CurrentContext != "10.0.0.8-5300" || file.Contexts[file.CurrentContext].UserToken != "token" {
		t.Fatalf("saved login = %+v %v", file, err)
	}
}

func TestDefaultContextPrefersOnlyInstalledLocalDeployment(t *testing.T) {
	local := func(uninstalled bool) config.Context {
		dir := t.TempDir()
		record := deploy.Record{Uninstalled: uninstalled}
		if err := (deploy.Store{Dir: dir}).Write(t.Context(), record); err != nil {
			t.Fatal(err)
		}
		return config.Context{Endpoint: "http://127.0.0.1:5300", Credential: &config.Credential{Type: "local_deployment", Name: deploy.LocalKeyPath(dir)}}
	}
	remote := config.Context{Endpoint: "https://cloud.example.test"}
	for _, test := range []struct {
		name     string
		contexts map[string]config.Context
		want     string
	}{
		{"none", nil, ""},
		{"only context", map[string]config.Context{"cloud": remote}, "cloud"},
		{"one local", map[string]config.Context{"cloud": remote, "old": local(true), "local": local(false)}, "local"},
		{"two local", map[string]config.Context{"a": local(false), "b": local(false)}, ""},
		{"two remote", map[string]config.Context{"a": remote, "b": remote}, ""},
	} {
		if got := defaultContext(config.File{Contexts: test.contexts}); got != test.want {
			t.Errorf("%s: defaultContext() = %q, want %q", test.name, got, test.want)
		}
	}
}
