package edge

import (
	"context"

	"regexp"
	"time"

	"github.com/langbot-app/langbot-cli/internal/result"
)

// DeviceInventory contains IDs only. A Core response cannot provide executable
// paths, command arguments or a different origin for the verification link.
type DeviceInventory struct {
	Name        string   `json:"name"`
	Programs    []string `json:"programs"`
	Installable []string `json:"installable"`
}

type DeviceApproval struct {
	Pairing
	Programs []string `json:"programs"`
	Status   string   `json:"status"`
}

type deviceChallenge struct {
	Device   string `json:"device_code"`
	User     string `json:"user_code"`
	Display  string `json:"display_code"`
	Lifetime int    `json:"expires_in"`
	Interval int    `json:"interval"`
	URI      string `json:"verification_uri"`
}

var (
	deviceCode  = regexp.MustCompile(`^[a-zA-Z0-9_-]{43}$`)
	browserCode = regexp.MustCompile(`^[a-zA-Z0-9_-]{32}$`)
	displayCode = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{4}$`)
)

func RuntimeEndpoint(endpoint string) (string, error) { return serviceURL(endpoint) }

// DeviceSetup handles the confidential device code within the HTTP transport.
// Only the browser link and the separate visual check reach the terminal.
func DeviceSetup(ctx context.Context, endpoint string, info DeviceInventory, prompt func(string, string)) (DeviceApproval, error) {
	var empty DeviceApproval
	base, err := serviceURL(endpoint)
	if err != nil {
		return empty, err
	}
	var challenge deviceChallenge
	if err := pairingPost(ctx, base+gateway+"/device/start", "", info, &challenge); err != nil {
		return empty, err
	}
	if !deviceCode.MatchString(challenge.Device) || !browserCode.MatchString(challenge.User) || !displayCode.MatchString(challenge.Display) || challenge.URI != "/home/runtimes/activate" || challenge.Lifetime < 1 || challenge.Lifetime > 300 || challenge.Interval < 1 || challenge.Interval > challenge.Lifetime {
		return empty, result.New("incompatible", "Invalid Core device activation response")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(challenge.Lifetime)*time.Second)
	defer cancel()
	prompt(base+challenge.URI+"#"+challenge.User, challenge.Display)
	for {
		select {
		case <-ctx.Done():
			return empty, result.New("auth", "Device activation cancelled or expired. Run lbctl setup again")
		case <-time.After(time.Duration(challenge.Interval) * time.Second):
		}
		var approval DeviceApproval
		err := pairingPost(ctx, base+gateway+"/device/poll", "", map[string]string{"device_code": challenge.Device}, &approval)
		if err != nil {
			return empty, err
		}
		switch approval.Status {
		case "pending":
			continue
		case "denied":
			return empty, result.New("permission", "Device activation was declined")
		case "expired":
			return empty, result.New("auth", "Device activation expired. Run lbctl setup again")
		case "approved":
			if approval.Valid() && approval.Programs != nil {
				allowed := map[string]bool{}
				for _, set := range [][]string{info.Programs, info.Installable} {
					for _, id := range set {
						allowed[id] = true
					}
				}
				for _, id := range approval.Programs {
					if !allowed[id] {
						return empty, result.New("permission", "Core selected an unknown or repeated program")
					}
					delete(allowed, id)
				}
				return approval, nil
			}
		}
		return empty, result.New("incompatible", "Invalid Core device approval")
	}
}
