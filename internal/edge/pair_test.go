package edge

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExchangePairingValidatesBothEnds(t *testing.T) {
	code := "lbp_" + strings.Repeat("z", 32)
	credential := "lbd_" + strings.Repeat("w", 43)
	for _, mode := range []string{"success", "redirect", "invalid", "too-large", "denied", "no-code", "reserved"} {
		t.Run(mode, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/prefix"+gateway+"/pair/exchange", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+code || r.URL.RawQuery != "" {
					t.Error("pairing request mismatch")
				}
				switch mode {
				case "redirect":
					http.Redirect(w, r, "/unrelated", http.StatusTemporaryRedirect)
				case "invalid":
					fmt.Fprint(w, "invalid "+credential)
				case "too-large":
					fmt.Fprint(w, strings.Repeat(" ", 16384)+credential)
				case "denied":
					http.Error(w, credential, http.StatusForbidden)
				case "no-code":
					fmt.Fprintf(w, `{"data":{"runtime_id":"desk","workspace_id":"space","credential":%q}}`, credential)
				case "reserved":
					fmt.Fprintf(w, `{"code":0,"data":{"runtime_id":"LOCAL","workspace_id":"space","credential":%q}}`, credential)
				default:
					fmt.Fprintf(w, `{"code":0,"data":{"runtime_id":"desk","workspace_id":"space","credential":%q}}`, credential)
				}
			})
			mux.HandleFunc("/unrelated", func(http.ResponseWriter, *http.Request) { t.Error("pairing followed a redirect") })
			host := httptest.NewServer(mux)
			defer host.Close()
			url, p, err := ExchangePairing(t.Context(), host.URL+"/prefix/", code)
			if mode == "success" {
				if err != nil || url != host.URL+"/prefix" || p.ID != "desk" || p.Workspace != "space" || p.Credential != credential {
					t.Fatalf("invalid exchange result: %v", err)
				}
			} else if err == nil || p.Credential != "" || strings.Contains(err.Error(), credential) || strings.Contains(err.Error(), code) {
				t.Error("untrusted exchange succeeded or disclosed a secret")
			}
		})
	}
	if _, _, err := ExchangePairing(t.Context(), "http://example.invalid", code); err == nil {
		t.Error("allowed insecure endpoint")
	}
	if _, _, err := ExchangePairing(t.Context(), "http://localhost", "invalid"); err == nil {
		t.Error("accepted malformed pairing code")
	}
}
