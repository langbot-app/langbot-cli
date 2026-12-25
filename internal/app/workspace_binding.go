package app

import (
	"context"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/config"
	"github.com/langbot-app/langbot-cli/internal/deploy"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

var contextNameSeparators = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// writeTargetError rejects a write that names two different targets.
func writeTargetError(conn config.Connection, options CheckOptions) error {
	if conn.Temporary && options.ContextSet {
		return result.New("precondition", i18n.T("--context and the endpoint point to different targets; use only one of them for writes"))
	}
	return nil
}

// bindWorkspace selects the Workspace the server reported for this credential
// and remembers it, so that a later credential for another Workspace is caught.
// Only a member of several Workspaces has to choose.
func (s *Service) bindWorkspace(ctx context.Context, conn config.Connection, identity api.Context) (config.Connection, error) {
	if strings.TrimSpace(conn.ExpectedWorkspaceUUID) != "" {
		return conn, workspaceBindingError(conn, identity)
	}
	if conn.UserToken != "" {
		workspaces, err := (api.Client{Transport: s.deps.Transport}).MemberWorkspaces(ctx, connectionTarget(conn))
		if err != nil {
			return conn, err
		}
		if len(workspaces) != 1 {
			return conn, workspaceUnboundError()
		}
	}
	conn.ExpectedWorkspaceUUID = identity.WorkspaceUUID
	if conn.Temporary {
		return conn, nil
	}
	var bindingErr error
	// A read-only configuration must not block a write whose target is known.
	_ = s.WithContext(ctx).update(func(file *config.File) error {
		saved, ok := file.Contexts[conn.Context]
		if !ok || !sameLocalEndpoint(saved.Endpoint, conn.Endpoint) {
			return nil
		}
		if saved.ExpectedWorkspaceUUID != "" {
			current := conn
			current.ExpectedWorkspaceUUID = saved.ExpectedWorkspaceUUID
			bindingErr = workspaceBindingError(current, identity)
			return nil
		}
		// A one-off key does not decide the Workspace of a context with its own key.
		if conn.UserToken == "" && saved.Credential != nil && conn.CredentialSource != savedCredentialSource(*saved.Credential) {
			return nil
		}
		saved.ExpectedWorkspaceUUID = identity.WorkspaceUUID
		file.Contexts[conn.Context] = saved
		return nil
	})
	return conn, bindingErr
}

func savedCredentialSource(credential config.Credential) string {
	if credential.Type == "env" {
		return "env:" + credential.Name
	}
	return credential.Type
}

// defaultContext picks the target when none was selected: the only saved
// context, or the only installed local deployment.
func defaultContext(file config.File) string {
	if len(file.Contexts) == 1 {
		for name := range file.Contexts {
			return name
		}
	}
	selected := ""
	for name, item := range file.Contexts {
		if item.Credential == nil || item.Credential.Type != "local_deployment" {
			continue
		}
		record, err := (deploy.Store{Dir: filepath.Dir(item.Credential.Name)}).Read()
		if err != nil || record.Uninstalled {
			continue
		}
		if selected != "" {
			return ""
		}
		selected = name
	}
	return selected
}

// contextForEndpoint returns the context saved for a URL, or a free name derived from its host.
func contextForEndpoint(file config.File, endpoint string) string {
	if current, ok := file.Contexts[file.CurrentContext]; ok && sameLocalEndpoint(current.Endpoint, endpoint) {
		return file.CurrentContext
	}
	for _, name := range sortedContextNames(file) {
		if sameLocalEndpoint(file.Contexts[name].Endpoint, endpoint) {
			return name
		}
	}
	base := "langbot"
	if parsed, err := url.Parse(endpoint); err == nil {
		if name := strings.Trim(contextNameSeparators.ReplaceAllString(parsed.Host, "-"), "-._"); name != "" {
			base = name
		}
	}
	name := base
	for index := 2; ; index++ {
		if _, exists := file.Contexts[name]; !exists {
			return name
		}
		name = base + "-" + strconv.Itoa(index)
	}
}

// PrefersMember reports whether the selected context has a login and no API key.
func (s *Service) PrefersMember(options CheckOptions) bool {
	if options.APIKeyStdin {
		return false
	}
	file, err := s.load()
	if err != nil {
		return false
	}
	conn, err := config.Resolve(file, config.Options{Context: options.Context, ContextSet: options.ContextSet, Endpoint: options.Endpoint, EndpointSet: options.EndpointSet}, s.deps.LookupEnv)
	return err == nil && !conn.Temporary && conn.CredentialSource == "" && file.Contexts[conn.Context].UserToken != ""
}
