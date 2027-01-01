package edge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeviceSetup(t *testing.T) {
	for _, scenario := range []string{"approve", "denied", "expired", "duplicate", "unknown", "redirect", "bad-link", "bad-code", "malformed", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			user := strings.Repeat("u", 32)
			device := strings.Repeat("d", 43)
			key := "lbd_" + strings.Repeat("k", 43)
			mux := http.NewServeMux()
			mux.HandleFunc("/base"+gateway+"/device/start", func(w http.ResponseWriter, r *http.Request) {
				var info DeviceInventory
				if r.Method != "POST" || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&info) != nil || info.Name != "my desk" || len(info.Programs) != 1 || len(info.Installable) != 1 {
					t.Error("unexpected inventory or credentials")
				}
				uri := "/home/runtimes/activate"
				display := "0123-ABCD"
				switch scenario {
				case "bad-link":
					uri = "https://other.example"
				case "bad-code":
					display = "invalid\ncode"
				case "redirect":
					http.Redirect(w, r, "/wrong", http.StatusTemporaryRedirect)
					return
				case "malformed":
					fmt.Fprint(w, device)
					return
				}
				fmt.Fprintf(w, `{"code":0,"data":{"device_code":%q,"user_code":%q,"display_code":%q,"verification_uri":%q,"interval":1,"expires_in":10}}`, device, user, display, uri)
			})
			mux.HandleFunc("/wrong", func(http.ResponseWriter, *http.Request) { t.Error("followed redirect") })
			pending := true
			mux.HandleFunc("/base"+gateway+"/device/poll", func(w http.ResponseWriter, r *http.Request) {
				var body map[string]string
				if r.Method != "POST" || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || body["device_code"] != device {
					t.Error("wrong credential")
				}
				if pending && scenario == "approve" {
					pending = false
					fmt.Fprint(w, `{"code":0,"data":{"status":"pending"}}`)
					return
				}
				status := "approved"
				programs := `["codex","kimi"]`
				switch scenario {
				case "duplicate":
					programs = `["kimi","kimi"]`
				case "unknown":
					programs = `["gemini"]`
				case "denied", "expired":
					status = scenario
				}
				fmt.Fprintf(w, `{"code":0,"data":{"runtime_id":"node","status":%q,"credential":%q,"workspace_id":"workspace","programs":%s}}`, status, key, programs)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			prompted := false
			got, err := DeviceSetup(ctx, srv.URL+"/base/", DeviceInventory{"my desk", []string{"kimi"}, []string{"codex"}}, func(link, code string) {
				prompted = true
				if link != srv.URL+"/base/home/runtimes/activate#"+user || code != "0123-ABCD" {
					t.Error("invalid verification notice")
				}
				if scenario == "cancel" {
					cancel()
				}
			})
			if scenario == "approve" {
				if err != nil || got.Credential != key || len(got.Programs) != 2 || !prompted {
					t.Fatal("approval failed", err)
				}
			} else if err == nil || got.Credential != "" || strings.Contains(err.Error(), device) || strings.Contains(err.Error(), key) {
				t.Error("unsafe response")
			}
			if (scenario == "bad-link" || scenario == "bad-code" || scenario == "redirect" || scenario == "malformed") && prompted {
				t.Error("prompted on an invalid challenge")
			}
		})
	}
}
