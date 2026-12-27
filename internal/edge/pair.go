package edge

import (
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
	client := http.Client{
		Timeout: 15 * time.Second, Transport: direct,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+gateway+"/pair/exchange", strings.NewReader("{}"))
	if err != nil {
		return "", Pairing{}, result.New("input", "Invalid pairing endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+code)
	resp, err := client.Do(req)
	if err != nil {
		return "", Pairing{}, result.New("network", "Pairing request interrupted. Check Core before requesting a new code")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		failure := result.New("auth", "Core rejected pairing. Check the endpoint and request a new code")
		failure.HTTPStatus = resp.StatusCode
		return "", Pairing{}, failure
	}
	var reply struct {
		Code *int    `json:"code"`
		Data Pairing `json:"data"`
	}
	const maxReply = 16 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil || len(data) > maxReply || json.Unmarshal(data, &reply) != nil || reply.Code == nil || *reply.Code != 0 || !reply.Data.Valid() {
		return "", Pairing{}, result.New("incompatible", "Core did not return a valid pairing confirmation")
	}
	return base, reply.Data, nil
}
