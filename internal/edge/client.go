// Package edge connects a locally authorized runtime to the Core gateway.
// Run clients deliberately have no dependency on the management API or credential store.
package edge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/langbot-app/langbot-cli/internal/endpoint"
	"github.com/langbot-app/langbot-cli/internal/result"
)

const (
	MaxArguments = 256 << 10
	gateway      = "/api/v1/runtimes"
	maxFile      = 10 << 20
	maxInput     = 100 << 20
	chunk        = 4 << 20
)

var idPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$")

func serviceURL(raw string) (string, error) {
	normalized, err := endpoint.Normalize(raw)
	if err != nil {
		return "", err
	}
	u, _ := url.Parse(normalized)
	host := u.Hostname()
	if u.Scheme != "https" && host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return "", result.New("input", "Runtime connections require HTTPS outside loopback")
	}
	return normalized, nil
}

type Client struct {
	url, token, dir string
	http            *http.Client
}

func NewClient(base, id, token, dir string, transport http.RoundTripper) (*Client, error) {
	if token == "" || strings.ContainsAny(token, " \t\r\n") || !idPattern.MatchString(id) || base == "" {
		return nil, result.New("auth", "Missing or invalid run credentials")
	}
	base, err := serviceURL(base)
	if err != nil {
		return nil, err
	}
	if transport == nil {
		// Never consult ambient proxy settings for a bearer token.
		transport = direct
	}
	return &Client{url: base + gateway + "/runs/" + id + "/", token: token, dir: dir, http: &http.Client{
		Timeout: 5 * time.Minute, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

var direct = &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second}

func (c *Client) post(ctx context.Context, op string, data []byte, query url.Values, limit int64) ([]byte, http.Header, error) {
	path := c.url + op
	mimeType := "application/json"
	if query != nil {
		path += "?" + query.Encode()
		mimeType = "application/octet-stream"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(data))
	if err != nil {
		return nil, nil, result.New("input", "Invalid run request")
	}
	req.Header.Set("Content-Type", mimeType)
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, result.New("network", "Run request interrupted. Verify the outcome before retrying writes")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if op == "reply.files" && resp.StatusCode == http.StatusBadGateway {
			// Keep only the known receipt code. Adapter diagnostics can contain private details.
			var receipt struct {
				Error string `json:"error"`
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4097))
			if readErr == nil && len(body) <= 4096 && json.Unmarshal(body, &receipt) == nil && receipt.Error == "file_delivery_unconfirmed" {
				failure := result.New("result_unknown", "File delivery was not confirmed. Check the original conversation before attempting another reply")
				failure.HTTPStatus, failure.ServerCode = resp.StatusCode, receipt.Error
				return nil, nil, failure
			}
		}
		kind := map[int]string{400: "input", 401: "auth", 403: "permission", 404: "not_found", 409: "precondition", 413: "input", 422: "input"}[resp.StatusCode]
		if kind == "" {
			kind = "server"
		}
		failure := result.New(kind, fmt.Sprintf("Core rejected %s (HTTP %d)", op, resp.StatusCode))
		failure.HTTPStatus = resp.StatusCode
		return nil, nil, failure
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, nil, result.New("server", "Incomplete or oversized run response")
	}
	return body, resp.Header, nil
}

func decode(data []byte) (any, error) {
	var value any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if !json.Valid(data) || dec.Decode(&value) != nil {
		return nil, result.New("server", "Invalid run response")
	}
	return value, nil
}

func (c *Client) Call(ctx context.Context, op string, args map[string]any) (any, error) {
	switch op {
	case "knowledge.list", "knowledge.search", "knowledge.read", "knowledge.edit", "history.list", "tool.describe", "tool.call", "workspace.describe", "workspace.call", "result.read", "resources.list", "interaction.request", "reply.files", "output.commit", "skill.list":
	default:
		return nil, result.New("input", "Unknown run operation")
	}
	data, err := json.Marshal(args)
	if err != nil || len(data) > MaxArguments {
		return nil, result.New("input", "Invalid or oversized run arguments")
	}
	body, _, err := c.post(ctx, op, data, nil, 4<<20)
	if err != nil {
		return nil, err
	}
	return decode(body)
}

func (c *Client) localRoot() (*os.Root, error) {
	if !filepath.IsAbs(c.dir) {
		return nil, result.New("input", "LBCTL_RUN_DIR must be an absolute directory")
	}
	return os.OpenRoot(c.dir)
}

func (c *Client) Download(ctx context.Context, ref, dest string, budget int64) (int64, error) {
	if !idPattern.MatchString(ref) || !filepath.IsLocal(dest) || budget < 0 {
		return 0, result.New("input", "Invalid attachment reference, destination or budget")
	}
	root, err := c.localRoot()
	if err != nil {
		return 0, err
	}
	defer root.Close()
	output, err := root.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, result.New("input", "Cannot create attachment destination. Choose a new path inside LBCTL_RUN_DIR")
	}
	complete := false
	defer func() {
		output.Close()
		if !complete {
			_ = root.Remove(dest)
		}
	}()
	var offset int64
	var size int64 = -1
	// The reference is opaque. Core chooses a bounded whole file or a stream
	// chunk using the run's authorized source. Never infer a storage backend.
	for {
		payload, _ := json.Marshal(map[string]any{"ref": ref, "offset": offset})
		data, h, err := c.post(ctx, "input.read", payload, nil, maxFile)
		if err != nil {
			return 0, err
		}
		n, err := strconv.ParseInt(h.Get("X-File-Size"), 10, 64)
		received := int64(len(data))
		whole := offset == 0 && received == n
		if err != nil || n < offset || n > min(budget, maxInput) || (size >= 0 && size != n) || (!whole && received != min(chunk, n-offset)) {
			return 0, result.New("server", "Inconsistent or oversized attachment")
		}
		size = n
		if _, err = output.Write(data); err != nil {
			return 0, err
		}
		offset += int64(len(data))
		if offset == size {
			break
		}
	}
	if err = output.Close(); err != nil {
		return 0, err
	}
	complete = true
	return offset, nil
}

// Upload snapshots the bounded file once so the bytes match the requested size.
func (c *Client) Upload(ctx context.Context, path, id, mimeType string) (any, error) {
	if id == "" {
		id = rand.Text()
	}
	if !idPattern.MatchString(id) || !filepath.IsLocal(path) {
		return nil, result.New("input", "Invalid upload ID or relative path")
	}
	root, err := c.localRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, result.New("input", "Expected a regular output file of at most 10 MiB")
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errors.New("output changed during upload")
	}
	if mimeType == "" {
		mimeType = mime.TypeByExtension(filepath.Ext(path))
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
	}
	if m, _, err := mime.ParseMediaType(mimeType); err == nil {
		mimeType = m
	} else {
		return nil, result.New("input", "Invalid output MIME type")
	}
	query := url.Values{"filename": {filepath.Base(path)}, "upload_id": {id}, "mime_type": {mimeType}}
	body, _, err := c.post(ctx, "output.upload", data, query, 1<<20)
	if err != nil {
		return nil, err
	}
	response, err := decode(body)
	if object, ok := response.(map[string]any); ok {
		object["upload_id"] = id
	}
	return response, err
}
