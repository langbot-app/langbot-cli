package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/langbot-app/langbot-cli/internal/result"
)

var (
	pairingCode = regexp.MustCompile(`^lbp_[a-zA-Z0-9_-]{32}$`)
	deviceKey   = regexp.MustCompile(`^lbd_[a-zA-Z0-9_-]{43}$`)
)

// Pairing is private state. Never pass it to output or diagnostics.
type Pairing struct {
	ID         string `json:"runtime_id"`
	Workspace  string `json:"workspace_id"`
	Credential string `json:"credential"`
}

func (p Pairing) Valid() bool {
	return !strings.EqualFold(p.ID, "local") && len(p.ID) <= 63 && idPattern.MatchString(p.ID) && idPattern.MatchString(p.Workspace) && deviceKey.MatchString(p.Credential)
}

// ExchangePairing sends a single-use code only to the selected Core. Neither
// the request nor the response uses the management context or its transport.
func ExchangePairing(ctx context.Context, endpoint, code string) (string, Pairing, error) {
	base, err := serviceURL(endpoint)
	if err != nil {
		return "", Pairing{}, err
	}
	if !pairingCode.MatchString(code) {
		return "", Pairing{}, result.New("input", "Supply a valid one-time runtime pairing code")
	}
	var p Pairing
	if err := pairingPost(ctx, base+gateway+"/pair/exchange", code, struct{}{}, &p); err != nil {
		return "", Pairing{}, err
	}
	if !p.Valid() {
		return "", Pairing{}, result.New("incompatible", "Core did not return a valid pairing confirmation")
	}
	return base, p, nil
}

// Pairing requests use a direct client, never send credentials to redirects,
// and do not forward Core error text or network diagnostics to the terminal.
func pairingPost(ctx context.Context, url, bearer string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return result.New("input", "Invalid device registration")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return result.New("input", "Invalid setup endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	client := http.Client{Timeout: 15 * time.Second, Transport: direct, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return result.New("network", "Device activation interrupted. Check Runtimes in Core before trying again")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e := result.New("auth", "Core rejected device activation. Check the endpoint and Core version")
		e.HTTPStatus = resp.StatusCode
		return e
	}
	const maxSize = 16 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	var reply struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err != nil || len(raw) > maxSize || json.Unmarshal(raw, &reply) != nil || reply.Code == nil || *reply.Code != 0 || json.Unmarshal(reply.Data, out) != nil {
		return result.New("incompatible", "Invalid Core device response")
	}
	return nil
}
