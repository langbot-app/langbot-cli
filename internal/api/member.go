package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

func (target Target) secret() string {
	if target.UserToken != "" {
		return target.UserToken
	}
	return target.APIKey
}

func (c Client) MemberWorkspaces(ctx context.Context, target Target) ([]any, error) {
	if target.UserToken == "" {
		return nil, result.RequiresMemberSession()
	}
	// The account directory precedes Workspace selection, including on a bound context.
	target.WorkspaceUUID = ""
	value, err := c.applicationJSON(ctx, target, http.MethodGet, "/api/v1/workspaces", nil, false)
	if err != nil {
		failure := result.AsError(err)
		if failure.HTTPStatus == http.StatusNotFound || failure.HTTPStatus == http.StatusMethodNotAllowed {
			failure.Kind, failure.Type = "incompatible", "incompatible"
			failure.Message = i18n.T("This Core does not provide the member Workspace directory")
		}
		return nil, failure
	}
	data, _ := value.(map[string]any)
	items, ok := data["workspaces"].([]any)
	if !ok {
		return nil, result.New("incompatible", i18n.T("Invalid member Workspace directory response"))
	}
	workspaces := make([]any, 0, len(items))
	for _, item := range items {
		row, _ := item.(map[string]any)
		id, _ := row["uuid"].(string)
		name, _ := row["name"].(string)
		if strings.TrimSpace(name) == "" || strings.TrimSpace(id) != id || strings.Contains(id, "***") || ValidateResourceID(id) != nil {
			return nil, result.New("incompatible", i18n.T("Invalid member Workspace directory response"))
		}
		workspaces = append(workspaces, map[string]any{"name": name, "uuid": id})
	}
	return workspaces, nil
}

func (c Client) MemberCapabilities(ctx context.Context, target Target) (Capabilities, error) {
	value, err := c.OperationList(ctx, target, "", "")
	if err != nil {
		return Capabilities{}, err
	}
	data, _ := value.(map[string]any)
	operations, ok := data["operations"].([]any)
	if !ok {
		return Capabilities{}, result.New("incompatible", i18n.T("Invalid member operation catalog response"))
	}
	capabilities := Capabilities{SchemaVersion: 1, Operations: map[string]bool{"operation.invoke": true}}
	// Member operations and their native HTTP adapters call the same service.
	nativeCapabilities := map[string]string{
		"knowledge.base.create":     "knowledge_base.create",
		"knowledge.base.delete":     "knowledge_base.delete",
		"knowledge.base.get":        "knowledge_base.get",
		"knowledge.base.list":       "knowledge_base.list",
		"knowledge.base.retrieve":   "knowledge_base.retrieve",
		"knowledge.base.update":     "knowledge_base.update",
		"knowledge.file.delete":     "knowledge_base.file.delete",
		"knowledge.file.list":       "knowledge_base.file.list",
		"knowledge.file.store":      "knowledge_base.file.store",
		"mcp.server.get":            "mcp_server.get",
		"mcp.server.test":           "mcp_server.test",
		"monitoring.message.detail": "monitoring.message_details",
	}
	for _, value := range operations {
		operation, _ := value.(map[string]any)
		identifier, _ := operation["id"].(string)
		if identifier != "" {
			capabilities.Operations[identifier] = true
			if alias, exists := nativeCapabilities[identifier]; exists {
				capabilities.Operations[alias] = true
			}
		}
	}
	return capabilities, nil
}

func (c Client) MemberContext(ctx context.Context, target Target) (Context, error) {
	value, err := c.applicationJSON(ctx, target, http.MethodGet, "/api/v1/workspaces/current", nil, false)
	if err != nil {
		return Context{}, err
	}
	data, _ := value.(map[string]any)
	workspace, _ := data["workspace"].(map[string]any)
	identifier, _ := workspace["uuid"].(string)
	permissions, ok := data["permissions"].([]any)
	if identifier == "" || !ok {
		return Context{}, result.New("incompatible", i18n.T("Invalid member Workspace response"))
	}
	identity := Context{WorkspaceUUID: identifier}
	instanceUUID, _ := workspace["instance_uuid"].(string)
	if strings.TrimSpace(instanceUUID) == instanceUUID && !strings.Contains(instanceUUID, "***") && ValidateResourceID(instanceUUID) == nil {
		identity.InstanceUUID = instanceUUID
	}
	for _, value := range permissions {
		permission, ok := value.(string)
		if !ok {
			return Context{}, result.New("incompatible", i18n.T("Invalid member permission response"))
		}
		identity.Permissions = append(identity.Permissions, permission)
	}
	return identity, nil
}

func (c Client) Login(ctx context.Context, target Target, email, password string, prompt func() (string, error)) (string, error) {
	target = Target{Endpoint: target.Endpoint, Timeout: target.Timeout}
	path := "/api/v1/user/auth"
	body := map[string]any{"user": email, "password": password}
	for attempt := 0; attempt < 2; attempt++ {
		reader, err := applicationBody(body)
		if err != nil {
			return "", err
		}
		response, cancel, err := c.applicationRequest(ctx, target, http.MethodPost, path, reader, "application/json")
		if err != nil {
			return "", err
		}
		data, large, readErr := readLimited(response.Body)
		response.Body.Close()
		cancel()
		if readErr != nil || large {
			return "", result.New("network", i18n.T("Failed to read login response"))
		}
		var parsed struct {
			Code json.RawMessage `json:"code"`
			Data struct {
				Token     string `json:"token"`
				Challenge string `json:"challenge_token"`
			} `json:"data"`
		}
		if json.Unmarshal(data, &parsed) != nil {
			return "", result.New("incompatible", i18n.T("Invalid login response"))
		}
		if string(parsed.Code) == `"password_login_disabled"` {
			failure := result.New("auth", i18n.T("Cloud does not support password login; use lbctl auth set-token --stdin"))
			failure.Type = "password_login_disabled"
			return "", failure
		}
		if attempt == 0 && string(parsed.Code) == `"totp_required"` && parsed.Data.Challenge != "" {
			code, err := prompt()
			if err != nil {
				return "", err
			}
			path = "/api/v1/user/totp/verify"
			body = map[string]any{"user": email, "code": code, "challenge_token": parsed.Data.Challenge}
			continue
		}
		if response.StatusCode >= 200 && response.StatusCode < 300 && isSuccessCode(parsed.Code) && parsed.Data.Token != "" {
			return parsed.Data.Token, nil
		}
		return "", result.New("auth", i18n.T("Login failed; check account, password or TOTP / recovery code"))
	}
	return "", result.New("auth", i18n.T("Login failed"))
}
