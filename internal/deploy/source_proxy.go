package deploy

import (
	"context"
	"fmt"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
)

type sourceProxy struct {
	http, https, all, bypass string
	local                    bool
}

func proxyAddress(value, scheme string) string {
	if value == "" || strings.Contains(value, "://") {
		return value
	}
	return scheme + "://" + value
}

func parseScutil(text string) sourceProxy {
	fields := map[string]string{}
	var bypass []string
	exceptions := false
	for _, line := range strings.Split(text, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), " : ")
		if !ok {
			exceptions = false
			continue
		}
		if key == "ExceptionsList" {
			exceptions = true
			continue
		}
		if exceptions {
			bypass = append(bypass, value)
		} else {
			fields[key] = value
		}
	}
	endpoint := func(prefix, scheme string) string {
		if fields[prefix+"Enable"] != "1" || fields[prefix+"Proxy"] == "" || fields[prefix+"Port"] == "" {
			return ""
		}
		return scheme + "://" + net.JoinHostPort(fields[prefix+"Proxy"], fields[prefix+"Port"])
	}
	return sourceProxy{http: endpoint("HTTP", "http"), https: endpoint("HTTPS", "http"), all: endpoint("SOCKS", "socks5"), bypass: strings.Join(bypass, ","), local: fields["ExcludeSimpleHostnames"] == "1"}
}

func parseInternetSettings(text string) sourceProxy {
	fields := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Fields(line)
		if len(parts) >= 3 {
			fields[parts[0]] = strings.Join(parts[2:], " ")
		}
	}
	var config sourceProxy
	if fields["ProxyEnable"] != "0x1" && fields["ProxyEnable"] != "1" {
		return config
	}
	for _, part := range strings.Split(fields["ProxyServer"], ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			config.http = proxyAddress(key, "http")
			config.https = config.http
			continue
		}
		switch strings.ToLower(key) {
		case "http":
			config.http = proxyAddress(value, "http")
		case "https":
			config.https = proxyAddress(value, "http")
		case "socks":
			config.all = proxyAddress(value, "socks5")
		}
	}
	var bypass []string
	for _, part := range strings.Split(fields["ProxyOverride"], ";") {
		part = strings.TrimSpace(part)
		if strings.EqualFold(part, "<local>") {
			config.local = true
		} else if part != "" {
			bypass = append(bypass, part)
		}
	}
	config.bypass = strings.Join(bypass, ",")
	return config
}

func detectSourceProxy(ctx context.Context, out io.Writer) sourceProxy {
	if systemProxyOff() {
		return sourceProxy{bypass: "*"}
	}
	env := func(key string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return os.Getenv(strings.ToLower(key))
	}
	config := sourceProxy{http: env("HTTP_PROXY"), https: env("HTTPS_PROXY"), all: env("ALL_PROXY"), bypass: env("NO_PROXY")}
	if config.http != "" || config.https != "" || config.all != "" {
		return config
	}
	var system sourceProxy
	switch runtime.GOOS {
	case "darwin":
		data, _ := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
		system = parseScutil(string(data))
	case "windows":
		data, _ := exec.CommandContext(ctx, "reg.exe", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`).Output()
		system = parseInternetSettings(string(data))
	default:
		return config
	}
	return system.available(ctx, config.bypass, out)
}

func systemProxyOff() bool { return strings.EqualFold(os.Getenv("LBCTL_SYSTEM_PROXY"), "off") }

func proxyVariable(name string) bool {
	switch strings.ToUpper(name) {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	}
	return false
}

func (config sourceProxy) available(ctx context.Context, bypass string, out io.Writer) sourceProxy {
	if bypass != "" {
		config.bypass = strings.Trim(config.bypass+","+bypass, ",")
	}
	checked := map[string]bool{}
	failed := false
	for _, entry := range []*string{&config.http, &config.https, &config.all} {
		if *entry == "" {
			continue
		}
		reachable, ok := checked[*entry]
		if !ok {
			endpoint, err := url.Parse(*entry)
			if err == nil {
				dialer := net.Dialer{Timeout: time.Second}
				conn, err := dialer.DialContext(ctx, "tcp", endpoint.Host)
				if err == nil {
					conn.Close()
					reachable = true
				} else {
					fmt.Fprintf(out, i18n.Human("System proxy %s unreachable; using direct connection where no proxy is available")+"\n", endpoint.Host)
				}
			}
			checked[*entry] = reachable
		}
		if !reachable {
			failed = true
			*entry = ""
		}
	}
	if failed && config.http == "" && config.https == "" && config.all == "" {
		config.bypass = "*"
	}
	return config
}

func (config sourceProxy) client(base *http.Client) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	client := *base
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	standard, ok := transport.(*http.Transport)
	if !ok {
		return base
	}
	clone := standard.Clone()
	h, s := config.http, config.https
	if h == "" {
		h = config.all
	}
	if s == "" {
		s = config.all
	}
	resolve := (&httpproxy.Config{HTTPProxy: h, HTTPSProxy: s, NoProxy: config.bypass, CGI: os.Getenv("REQUEST_METHOD") != ""}).ProxyFunc()
	clone.Proxy = func(req *http.Request) (*url.URL, error) {
		if config.bypassesHost(req.URL.Hostname()) {
			return nil, nil
		}
		return resolve(req.URL)
	}
	client.Transport = clone
	return &client
}

func (config sourceProxy) bypassesHost(host string) bool {
	if config.local && !strings.ContainsAny(host, ".:") {
		return true
	}
	for _, pattern := range strings.Split(config.bypass, ",") {
		if strings.Contains(pattern, "*") {
			if match, _ := path.Match(strings.ToLower(strings.TrimSpace(pattern)), strings.ToLower(host)); match {
				return true
			}
		}
	}
	return false
}

func (config sourceProxy) childEnv(env []string, targets ...string) []string {
	if config.bypass == "*" {
		config.bypass = "*,0.0.0.0/0,::/0"
	}
	for _, target := range targets {
		address, err := url.Parse(target)
		if err == nil && address.Host != "" && config.bypassesHost(address.Hostname()) {
			config.bypass = strings.Trim(config.bypass+","+address.Hostname(), ",")
		}
	}
	config.bypass = strings.ReplaceAll(config.bypass, "*.", ".")
	for key, value := range map[string]string{"HTTP_PROXY": config.http, "HTTPS_PROXY": config.https, "ALL_PROXY": config.all, "NO_PROXY": config.bypass} {
		if value != "" {
			env = append(env, key+"="+value, strings.ToLower(key)+"="+value)
		}
	}
	return env
}

func sourceRoute(client *http.Client, address string) string {
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if transport, ok := client.Transport.(*http.Transport); err == nil && ok && transport.Proxy != nil {
		if proxy, err := transport.Proxy(req); err == nil && proxy != nil {
			return fmt.Sprintf(i18n.Human("via proxy %s"), proxy.Host)
		}
	}
	return i18n.Human("direct")
}
