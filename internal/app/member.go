package app

import (
	"context"
	"io"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/config"
	"github.com/langbot-app/langbot-cli/internal/endpoint"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

func connectionTarget(conn config.Connection) api.Target {
	target := api.Target{
		Endpoint: conn.Endpoint, Timeout: conn.Timeout, TimeoutIsDefault: conn.TimeoutIsDefault,
		APIKey: conn.APIKey, UserToken: conn.UserToken,
	}
	if conn.UserToken != "" && !conn.Temporary {
		target.WorkspaceUUID = conn.ExpectedWorkspaceUUID
	}
	return target
}

func (s *Service) AuthConnection(options CheckOptions) (config.Connection, error) {
	file, err := s.load()
	if err != nil {
		return config.Connection{}, err
	}
	conn, err := config.Resolve(file, config.Options{Context: options.Context, ContextSet: options.ContextSet, Endpoint: options.Endpoint, EndpointSet: options.EndpointSet, Timeout: options.Timeout, TimeoutSet: options.TimeoutSet}, s.deps.LookupEnv)
	if err != nil {
		return conn, err
	}
	if conn.Temporary {
		// Logging in to a new URL saves it; a URL that is already saved keeps its context.
		conn.Context = contextForEndpoint(file, conn.Endpoint)
	}
	return conn, nil
}

func (s *Service) MemberWorkspaces(ctx context.Context, options CheckOptions) (Result, error) {
	if options.APIKeyStdin {
		return Result{}, result.New("input", i18n.T("workspace list uses the member session and cannot use --api-key-stdin"))
	}
	conn, err := s.connection(config.AsMember(ctx), config.Options{Context: options.Context, ContextSet: options.ContextSet, Endpoint: options.Endpoint, EndpointSet: options.EndpointSet, Timeout: options.Timeout, TimeoutSet: options.TimeoutSet})
	if err != nil {
		return Result{}, err
	}
	response := Result{Meta: connectionMeta(conn)}
	workspaces, err := (api.Client{Transport: s.deps.Transport}).MemberWorkspaces(ctx, connectionTarget(conn))
	if err == nil {
		response.Data = map[string]any{"workspaces": workspaces}
	}
	return response, err
}

func (s *Service) SaveMemberToken(ctx context.Context, conn config.Connection, token string) error {
	return s.WithContext(ctx).update(func(file *config.File) error {
		selected, ok := file.Contexts[conn.Context]
		if !ok && conn.Temporary && token != "" {
			selected, ok = config.Context{Endpoint: conn.Endpoint}, true
		}
		normalized, err := endpoint.Normalize(selected.Endpoint)
		if !ok || err != nil || normalized != conn.Endpoint {
			return result.New("precondition", i18n.T("context changed; log in again"))
		}
		selected.UserToken = token
		file.Contexts[conn.Context] = selected
		if token != "" && (conn.Temporary || file.CurrentContext == "") {
			file.CurrentContext = conn.Context
		}
		return nil
	})
}

func (s *Service) ImageDownload(ctx context.Context, options CheckOptions, key string, destination io.Writer) error {
	conn, err := s.connection(ctx, config.Options{Context: options.Context, ContextSet: options.ContextSet, Endpoint: options.Endpoint, EndpointSet: options.EndpointSet, Timeout: options.Timeout, TimeoutSet: options.TimeoutSet, APIKeyStdin: options.APIKeyStdin})
	if err != nil {
		return err
	}
	if conn.APIKey == "" && conn.UserToken == "" {
		return result.AuthSetupError("missing_api_key", "LANGBOT_API_KEY")
	}
	return (api.Client{Transport: s.deps.Transport}).ImageDownload(ctx, connectionTarget(conn), key, destination)
}
