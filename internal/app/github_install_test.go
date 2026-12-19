package app

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langbot-app/langbot-cli/internal/clientidentity"
)

func TestResolveGitHubURLUsesReleaseIDsWithoutCredentials(t *testing.T) {
	ctx := clientidentity.WithContext(context.Background(), "0.4.1", "plugin.install.github")
	link := "https://github.com/org/repo/releases/download/v1/test.lbpkg"
	body := map[string]any{"owner": "org", "repo": "repo", "release_tag": "v1", "asset_url": link, "release_id": nil, "asset_id": nil}
	transport := taskRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.UserAgent() != clientidentity.UserAgent(ctx) || r.Header.Get("X-LangBot-Client-Command") != "" {
			t.Fatal("GitHub must receive the versioned UA without the Core command header")
		}
		if r.URL.String() != "https://api.github.com/repos/org/repo/releases/tags/v1" || r.Header.Get("Authorization") != "" {
			t.Fatalf("unsafe metadata request: %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":42,"tag_name":"v1","assets":[{"id":99,"browser_download_url":"` + link + `"}]}`)), Header: make(http.Header)}, nil
	})
	resolved, err := resolveGitHubPluginAsset(ctx, transport, body)
	if err != nil || resolved["release_id"] != int64(42) || resolved["asset_id"] != int64(99) || resolved["asset_url"] != nil {
		t.Fatalf("resolved=%#v err=%v", resolved, err)
	}
	if body["asset_url"] != link {
		t.Fatal("mutated caller body")
	}
}

func TestResolveGitHubURLRejectsUntrustedURLBeforeNetwork(t *testing.T) {
	body := map[string]any{"owner": "org", "repo": "repo", "release_tag": "v1", "asset_url": "http://127.0.0.1/internal"}
	transport := taskRoundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network"); return nil, nil })
	if _, err := resolveGitHubPluginAsset(context.Background(), transport, body); err == nil {
		t.Fatal("expected rejection")
	}
}

func TestResolveGitHubExplicitIDsNeedNoMetadataRequest(t *testing.T) {
	body := map[string]any{"release_id": 42, "asset_id": 99}
	transport := taskRoundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network"); return nil, nil })
	if _, err := resolveGitHubPluginAsset(context.Background(), transport, body); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubBranchNeverUsesReleaseMetadataForPermissions(t *testing.T) {
	transport := taskRoundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network"); return nil, nil })
	body := map[string]any{"source_type": "branch", "owner": "org", "repo": "repo", "ref": "staging", "asset_url": "https://github.com/org/repo/releases/download/v1/test.lbpkg"}
	if _, err := resolveGitHubPluginAsset(context.Background(), transport, body); err != nil {
		t.Fatal(err)
	}
	body["asset_id"] = 99
	service := New(Dependencies{Transport: transport})
	for _, dryRun := range []bool{true, false} {
		_, err := service.PluginInstallGitHub(context.Background(), body, dryRun, false, WaitOptions{ConfirmPermissions: true}, CheckOptions{})
		if err == nil || !strings.Contains(err.Error(), "lbctl plugin permissions get") {
			t.Fatalf("dry-run %t: expected branch permission review instructions, got %v", dryRun, err)
		}
	}
}
