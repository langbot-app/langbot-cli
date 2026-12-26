package harness

import (
	"errors"
	"net/url"
	"sort"
	"strings"
)

var invalidMCP = errors.New("invalid MCP server configuration")

// Stdio is an executable definition. It may only originate in local policy.
// Remote descriptors are reconstructed from ACP HTTP/SSE fields exclusively.
func (cfg Config) servers() ([]map[string]any, error) {
	result := make([]map[string]any, 0, len(cfg.Policy.LocalMCP)+len(cfg.MCPServers))
	names := map[string]bool{}
	for i, list := range [][]map[string]any{cfg.Policy.LocalMCP, cfg.MCPServers} {
		for _, server := range list {
			name, _ := server["name"].(string)
			if name == "" || names[name] {
				return nil, invalidMCP
			}
			names[name] = true
			kind, _ := server["type"].(string)
			if kind == "" {
				kind, _ = server["transport"].(string)
			}
			item := map[string]any{"name": name, "type": kind}
			switch kind {
			case "http", "sse":
				address, _ := server["url"].(string)
				parsed, err := url.Parse(address)
				if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || server["command"] != nil {
					return nil, invalidMCP
				}
				headers, err := pairs(server["headers"])
				if err != nil {
					return nil, err
				}
				item["url"], item["headers"] = address, headers
			case "stdio":
				command, _ := server["command"].(string)
				if i != 0 || command == "" || shell(command) {
					return nil, invalidMCP
				}
				env, err := pairs(server["env"])
				if err != nil {
					return nil, err
				}
				args := server["args"]
				if args == nil {
					args = []string{}
				}
				item["command"], item["args"], item["env"] = command, args, env
			default:
				return nil, invalidMCP
			}
			result = append(result, item)
		}
	}
	return result, nil
}

func pairs(raw any) ([]map[string]string, error) {
	result := []map[string]string{}
	add := func(name string, value any) error {
		text, ok := value.(string)
		if !ok || name == "" || strings.ContainsAny(name+text, "\r\n\x00") {
			return invalidMCP
		}
		result = append(result, map[string]string{"name": name, "value": text})
		return nil
	}
	switch entries := raw.(type) {
	case nil:
	case map[string]any:
		for key, v := range entries {
			if err := add(key, v); err != nil {
				return nil, err
			}
		}
		sort.Slice(result, func(i, j int) bool { return result[i]["name"] < result[j]["name"] })
	case []any:
		for _, entry := range entries {
			pair, _ := entry.(map[string]any)
			name, _ := pair["name"].(string)
			if err := add(name, pair["value"]); err != nil {
				return nil, err
			}
		}
	default:
		return nil, invalidMCP
	}
	return result, nil
}
