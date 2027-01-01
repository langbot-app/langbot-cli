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
	for _, scenario := range []string{"approve", "denied", "expired", "legacy-selection", "redirect", "bad-link", "bad-code", "malformed", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			user := strings.Repeat("u", 32)
			device := strings.Repeat("d", 43)
			key := "lbd_" + strings.Repeat("k", 43)
			mux := http.NewServeMux()
			mux.HandleFunc("/base"+gateway+"/device/start", func(w http.ResponseWriter, r *http.Request) {
				var info map[string]string
				if r.Method != "POST" || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&info) != nil || info["name"] != "my desk" || len(info) != 1 {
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
				legacy := ""
				switch scenario {
				case "legacy-selection":
					legacy = `,"programs":["kimi"]`
				case "denied", "expired":
					status = scenario
				}
				fmt.Fprintf(w, `{"code":0,"data":{"runtime_id":"node","status":%q,"credential":%q,"workspace_id":"workspace"%s}}`, status, key, legacy)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			prompted := false
			got, err := DeviceSetup(ctx, srv.URL+"/base/", "my desk", func(link, code string) {
				prompted = true
				if link != srv.URL+"/base/home/runtimes/activate#"+user || code != "0123-ABCD" {
					t.Error("invalid verification notice")
				}
				if scenario == "cancel" {
					cancel()
				}
			})
			if scenario == "approve" {
				if err != nil || got.Credential != key || !prompted {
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
