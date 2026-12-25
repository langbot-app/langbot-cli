package app

import (
	"context"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

type OperationSession struct {
	Client    api.Client
	Target    api.Target
	preflight WritePreflight
	service   *Service
	ctx       context.Context
	options   CheckOptions
}

func (s *Service) OpenOperations(ctx context.Context, options CheckOptions, stream bool) (*OperationSession, error) {
	conn, identity, err := s.connectionWithIdentity(ctx, options)
	if err != nil {
		return nil, err
	}
	preflight := WritePreflight{Connection: conn, Identity: identity}
	if conn.UserToken != "" {
		return &OperationSession{Client: api.Client{Transport: s.deps.Transport}, Target: readTarget(preflight), preflight: preflight, service: s, ctx: ctx, options: options}, nil
	}
	capabilities, err := s.capabilities(ctx, conn)
	if err != nil {
		return nil, err
	}
	if !capabilities.Operations["operation.invoke"] {
		return nil, result.New("incompatible", i18n.T("Core did not confirm support for operation.invoke with this API key"))
	}
	if stream && !capabilities.Operations["operation.stream"] {
		return nil, result.New("incompatible", i18n.T("Core did not confirm support for operation.stream with this API key"))
	}
	preflight.Capabilities = capabilities
	return &OperationSession{Client: api.Client{Transport: s.deps.Transport}, Target: readTarget(preflight), preflight: preflight, service: s, ctx: ctx, options: options}, nil
}

func (session *OperationSession) Result(value any) Result {
	return Result{Data: value, Meta: session.preflight.Meta()}
}

func OperationWrites(description map[string]any) bool {
	risk, _ := description["risk"].(string)
	effect, _ := description["side_effect"].(bool)
	return effect || risk == "write" || risk == "high" || risk == "dangerous"
}

func (session *OperationSession) Authorize(description map[string]any) error {
	if permission, _ := description["permission"].(string); permission != "" && !hasPermission(session.preflight.Identity, permission) {
		return missingPermission(session.preflight.Connection, permission, false)
	}
	if !OperationWrites(description) {
		return nil
	}
	conn := session.preflight.Connection
	if err := writeTargetError(conn, session.options); err != nil {
		return err
	}
	conn, err := session.service.bindWorkspace(session.ctx, conn, session.preflight.Identity)
	if err != nil {
		return err
	}
	session.preflight.Connection = conn
	session.Target = readTarget(session.preflight)
	return nil
}
