package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/langbot-app/langbot-cli/internal/clientidentity"
	"github.com/langbot-app/langbot-cli/internal/endpoint"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

const operationsPath = "/api/v1/operations"

const (
	// Core bounds the UTF-8 Markdown and the encoded HTTP request separately.
	MaxKnowledgeMarkdownBytes = 4 << 20
	MaxKnowledgeRequestBytes  = 10 << 20
	// A control byte can become six JSON bytes. Leave room for the receipt.
	maxKnowledgeResponseBytes = 6*MaxKnowledgeMarkdownBytes + maxResponseBytes
	// Core can spend 20 minutes on synchronous indexing before publication.
	knowledgeWriteTimeout = 21 * time.Minute
)

// MaxArtifactBytes matches Core's authenticated Artifact read limit.
const MaxArtifactBytes int64 = 10 << 20

func ValidateOperationID(identifier string) error {
	if identifier == "" || strings.IndexFunc(identifier, func(character rune) bool {
		return !(character >= 'a' && character <= 'z' || character >= '0' && character <= '9' || character == '_' || character == '.')
	}) >= 0 || strings.Contains(identifier, "..") {
		return result.New("input", i18n.T("Operation ID must contain only lowercase letters, digits, underscores and dots"))
	}
	return nil
}

func (c Client) applicationRequest(ctx context.Context, target Target, method, path string, body io.Reader, contentType string) (*http.Response, context.CancelFunc, error) {
	base, err := endpoint.Normalize(target.Endpoint)
	if err != nil {
		return nil, nil, result.New("input", i18n.T("Invalid service URL"))
	}
	timeout := target.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	request, err := http.NewRequestWithContext(callCtx, method, strings.TrimRight(base, "/")+path, body)
	if err != nil {
		cancel()
		return nil, nil, result.New("input", i18n.T("Unable to construct operation request"))
	}
	target.authenticate(request)
	request.Header.Set("Content-Type", contentType)
	clientidentity.Apply(request)
	client := &http.Client{Transport: c.Transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		failure := transportError(callCtx, err)
		cancel()
		return nil, nil, failure
	}
	return response, cancel, nil
}

func applicationBody(body map[string]any) (io.Reader, error) {
	return encodeApplicationBody(body, false)
}

func encodeApplicationBody(body map[string]any, document bool) (io.Reader, error) {
	limit := maxRequestBytes
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	if document {
		limit = MaxKnowledgeRequestBytes
		// The payload goes to an HTTP JSON endpoint, not an HTML script tag.
		encoder.SetEscapeHTML(false)
	}
	if err := encoder.Encode(bodyOrEmpty(body)); err != nil || encoded.Len()-1 > limit {
		return nil, result.New("input", i18n.T("Operation request body is invalid or too large"))
	}
	// Drop the encoder's trailing newline before measuring the request on the wire.
	encoded.Truncate(encoded.Len() - 1)
	return &encoded, nil
}

type applicationOptions struct {
	document     bool
	bare         bool
	setupChoices bool
}

func applicationResponse(response *http.Response, target Target, bare bool) (any, error) {
	return decodeApplicationResponse(response, target, applicationOptions{bare: bare})
}

func decodeApplicationResponse(response *http.Response, target Target, options applicationOptions) (any, error) {
	limit := maxResponseBytes
	if options.document && response.StatusCode >= 200 && response.StatusCode < 300 {
		limit = maxKnowledgeResponseBytes
	}
	data, tooLarge, err := readLimitedBytes(response.Body, limit)
	if err != nil || tooLarge {
		return nil, result.New("network", i18n.T("Failed to read operation response, or response too large"))
	}
	parsed, parseErr := parseEnvelope(data)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		requestID := responseRequestID(response.Header, parsed, target.secret())
		choiceDenied := options.setupChoices && response.StatusCode == http.StatusForbidden && safeServerCode(parsed.Code, target.secret()) == "permission_denied"
		if target.UserToken != "" && !choiceDenied && (response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden) {
			failure := result.RequiresMemberSession()
			failure.HTTPStatus = response.StatusCode
			failure.RequestID = requestID
			return nil, failure
		}
		return nil, httpError(response.StatusCode, parsed.Code, requestID, target.secret())
	}
	if !options.bare {
		if parseErr != nil {
			return nil, result.New("incompatible", i18n.T("Invalid operation response format"))
		}
		if !isSuccessCode(parsed.Code) {
			return nil, businessError(parsed.Code, responseRequestID(response.Header, parsed, target.secret()), response.StatusCode, target.secret())
		}
		data = parsed.Data
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, result.New("incompatible", i18n.T("Operation response is not valid JSON"))
	}
	return redactConnectionSecret(value, target.secret()), nil
}

func (c Client) OperationList(ctx context.Context, target Target, domain, search string) (any, error) {
	query := url.Values{}
	if domain != "" {
		query.Set("domain", domain)
	}
	if search != "" {
		query.Set("q", search)
	}
	return c.applicationJSON(ctx, target, http.MethodGet, operationsPath+"?"+query.Encode(), nil, true)
}

func (c Client) OperationDescribe(ctx context.Context, target Target, identifier string) (map[string]any, error) {
	if err := ValidateOperationID(identifier); err != nil {
		return nil, err
	}
	value, err := c.applicationJSON(ctx, target, http.MethodGet, operationsPath+"/"+identifier, nil, true)
	if err != nil {
		return nil, err
	}
	description, ok := value.(map[string]any)
	if !ok || description["id"] != identifier {
		return nil, result.New("incompatible", i18n.T("Invalid operation description format"))
	}
	return description, nil
}

// KnowledgeDocumentWrite identifies the operations that synchronously rebuild a document's index.
func KnowledgeDocumentWrite(identifier string) bool {
	switch identifier {
	case "knowledge.document.create", "knowledge.document.save", "knowledge.document.edit", "knowledge.document.restore":
		return true
	}
	return false
}

func (c Client) OperationCall(ctx context.Context, target Target, identifier string, body map[string]any) (any, error) {
	if err := ValidateOperationID(identifier); err != nil {
		return nil, err
	}
	write := KnowledgeDocumentWrite(identifier)
	if write && (target.TimeoutIsDefault || target.Timeout <= 0) {
		target.Timeout = knowledgeWriteTimeout
	}
	opts := applicationOptions{document: write || identifier == "knowledge.document.get" || identifier == "knowledge.document.version"}
	value, err := c.readApplicationJSON(ctx, target, http.MethodPost, operationsPath+"/"+identifier, body, opts)
	if write && err != nil && result.AsError(err).Kind == "network" {
		// A lost reply can follow a committed version. Never retry the write.
		return nil, writeUnknown(result.AsError(err))
	}
	return value, err
}

// AssistantSetupChoices submits one decision on an existing member conversation.
func (c Client) AssistantSetupChoices(ctx context.Context, target Target, id string, revision int64, choices map[string]string) (any, error) {
	if target.UserToken == "" {
		return nil, result.RequiresMemberSession()
	}
	path, err := resourcePath("/api/v1/assistant/conversations", id)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"revision": revision, "choices": choices}
	value, err := c.readApplicationJSON(ctx, target, http.MethodPost, path+"/turn", body, applicationOptions{setupChoices: true})
	if err != nil {
		if failure := result.AsError(err); failure.HTTPStatus == http.StatusConflict && failure.ServerCode == "stale_turn" {
			failure.Kind, failure.Type = "precondition", "precondition"
			failure.Message = i18n.T("Conversation changed. Review the latest turn")
			return nil, failure
		}
		return nil, classifyWriteError(err)
	}
	return value, nil
}

// The filesystem SDK exports stored ZIP entries: at most 256 MiB of file
// data, 2,048 local/central headers, two copies of each UTF-8 path, and EOCD.
// The stored manifest bounds all path bytes and can expand in JSON escaping.
const maxSkillManifestBytes = 4 << 20
const maxSkillDownloadBytes = (256 << 20) + 76*2048 + 2*maxSkillManifestBytes + 22
const maxSkillDownloadMetadata = 6*maxSkillManifestBytes + maxResponseBytes

// SkillPackageExport returns the encoded archive separately so the caller can
// stream it to disk without copying it through redaction or the output envelope.
func (c Client) SkillPackageExport(ctx context.Context, target Target, body map[string]any, openOutput func() (*os.File, error)) (*SkillPackageFile, error) {
	reader, err := applicationBody(body)
	if err != nil {
		return nil, err
	}
	res, cancel, err := c.applicationRequest(ctx, target, http.MethodPost, operationsPath+"/skill.package.get", reader, "application/json")
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		failure := *res
		failure.Body = io.NopCloser(io.LimitReader(res.Body, maxResponseBytes))
		_, err := applicationResponse(&failure, target, false)
		return nil, err
	}
	return readSkillPackageExport(ctx, res, target, maxSkillDownloadBytes, maxSkillDownloadMetadata, openOutput)
}

func readSkillPackageExport(ctx context.Context, res *http.Response, target Target, maxArchive, maxMeta int, openOutput func() (*os.File, error)) (*SkillPackageFile, error) {
	maxWire := int64(base64.StdEncoding.EncodedLen(maxArchive) + maxMeta)
	tooLarge := func() error {
		return protocolError(i18n.T("Service response is too large"), res.StatusCode, responseRequestID(res.Header, envelope{}, target.secret()))
	}
	if res.ContentLength > maxWire {
		return nil, tooLarge()
	}
	source := &skillResponseReader{Reader: res.Body}
	limited := &io.LimitedReader{R: source, N: maxWire + 1}
	var metaReader io.Reader = limited
	var archiveReader io.Reader
	var archiveLength int
	var err error
	staged := skillPackageSpool{open: openOutput}
	if res.ContentLength <= 0 || res.ContentLength > maxResponseBytes {
		metaReader, archiveReader, archiveLength, err = splitSkillPackageContent(limited, maxArchive, maxMeta, &staged)
		if err != nil {
			switch {
			case limited.N == 0:
				return nil, tooLarge()
			case source.err != nil:
				return nil, transportError(ctx, source.err)
			default:
				return nil, err
			}
		}
	}
	decoder := json.NewDecoder(metaReader)
	decoder.UseNumber()
	var wire struct {
		Code      json.RawMessage
		Data      any
		RequestID string `json:"request_id"`
	}
	err = decoder.Decode(&wire)
	if err == nil {
		var trailing json.RawMessage
		if err = decoder.Decode(&trailing); err == io.EOF {
			err = nil
		} else if err == nil {
			err = result.New("incompatible", i18n.T("Invalid operation response format"))
		}
	}
	if limited.N == 0 {
		return nil, tooLarge()
	}
	id := responseRequestID(res.Header, envelope{RequestID: wire.RequestID}, target.secret())
	if err != nil {
		if source.err != nil {
			return nil, transportError(ctx, source.err)
		}
		return nil, protocolError(i18n.T("Invalid operation response format"), res.StatusCode, id)
	}
	total := maxWire + 1 - limited.N
	if res.ContentLength > 0 && total != res.ContentLength {
		return nil, protocolError(i18n.T("Invalid operation response format"), res.StatusCode, id)
	}
	if !isSuccessCode(wire.Code) {
		if total > maxResponseBytes {
			return nil, tooLarge()
		}
		if len(wire.Code) == 0 {
			return nil, protocolError(i18n.T("Invalid operation response format"), res.StatusCode, id)
		}
		return nil, businessError(wire.Code, id, res.StatusCode, target.secret())
	}
	if staged.err != nil {
		return nil, staged.err
	}
	data, _ := wire.Data.(map[string]any)
	encoded, ok := data["content"].(string)
	if archiveReader == nil {
		archiveReader, archiveLength = strings.NewReader(encoded), len(encoded)
	}
	if total-int64(archiveLength) > int64(maxMeta) || archiveLength > base64.StdEncoding.EncodedLen(maxArchive) {
		return nil, tooLarge()
	}
	if !ok {
		return nil, result.New("input", i18n.T("Output does not contain the specified base64 field"))
	}
	delete(data, "content")
	p := &SkillPackageFile{encoded: archiveReader, max: int64(maxArchive)}
	p.checksum, p.hasChecksum = data["sha256"]
	p.size, p.hasSize = data["size"]
	p.Metadata = redactConnectionSecret(data, target.secret()).(map[string]any)
	return p, nil
}

type skillResponseReader struct {
	io.Reader
	err error
}

// The regular Core response starts with unescaped base64. Stage that field
// in the caller's atomic output file so memory scales with metadata. ReadAt
// can later decode over the same file: each four bytes shrink to three.
type skillPackageSpool struct {
	open func() (*os.File, error)
	file *os.File
	err  error
}

func (s *skillPackageSpool) write(block []byte) {
	if s.err != nil || len(block) == 0 {
		return
	}
	if s.file == nil {
		s.file, s.err = s.open()
	}
	if s.err == nil {
		if _, err := s.file.Write(block); err != nil {
			s.err = result.New("input", i18n.T("Unable to save decoded file"))
		}
	}
}

func (s *skillPackageSpool) reader(size int) io.Reader {
	if s.err != nil || s.file == nil {
		// A local error is reported only after checking the server envelope.
		// Omitting the previously scanned string bytes leaves it valid JSON.
		return strings.NewReader("")
	}
	return io.NewSectionReader(s.file, 0, int64(size))
}

func splitSkillPackageContent(body io.Reader, maxArchive, maxMeta int, staged *skillPackageSpool) (metadata, archive io.Reader, size int, err error) {
	const prefix = `{"code":0,"data":{"content":"`
	reader := bufio.NewReaderSize(body, 64<<10)
	start, _ := reader.Peek(len(prefix))
	if string(start) != prefix {
		return reader, nil, 0, nil
	}
	_, _ = reader.Discard(len(prefix))
	replay := func(tail io.Reader) io.Reader {
		return io.MultiReader(strings.NewReader(prefix), staged.reader(size), tail)
	}
	invalid := func() error { return result.New("incompatible", i18n.T("Invalid operation response format")) }
	tooLarge := func() error { return result.New("incompatible", i18n.T("Service response is too large")) }
	for {
		block, readErr := reader.ReadSlice('"')
		if bytes.IndexByte(block, '\\') >= 0 {
			return replay(io.MultiReader(bytes.NewReader(block), reader)), nil, 0, nil
		}
		if readErr == nil {
			block = block[:len(block)-1]
		} else if readErr != bufio.ErrBufferFull {
			return nil, nil, 0, invalid()
		}
		for _, char := range block {
			if char < 0x20 {
				return nil, nil, 0, invalid()
			}
		}
		size += len(block)
		if size > base64.StdEncoding.EncodedLen(maxArchive) {
			return nil, nil, 0, tooLarge()
		}
		staged.write(block)
		if readErr == nil {
			break
		}
	}
	// The original quote is part of the envelope. Account for it before
	// reading a possibly untrusted manifest; the large field is already held.
	budget := maxMeta - len(prefix) - 1
	if budget < 0 {
		return nil, nil, 0, tooLarge()
	}
	tail, readErr := io.ReadAll(io.LimitReader(reader, int64(budget)+1))
	if readErr != nil {
		return nil, nil, 0, readErr
	}
	if len(tail) > budget {
		return nil, nil, 0, tooLarge()
	}
	const stub = prefix + "\""
	meta := func() io.Reader { return io.MultiReader(strings.NewReader(stub), bytes.NewReader(tail)) }
	// A duplicate (including an escaped key) must use standard JSON field
	// selection. Otherwise the first archive could be paired with later metadata.
	var check struct {
		Data struct{ Content skillContentCount }
	}
	if json.NewDecoder(meta()).Decode(&check) != nil || check.Data.Content != 1 {
		return replay(io.MultiReader(strings.NewReader("\""), bytes.NewReader(tail))), nil, 0, nil
	}
	return meta(), staged.reader(size), size, nil
}

type skillContentCount int

func (count *skillContentCount) UnmarshalJSON([]byte) error { (*count)++; return nil }

func (r *skillResponseReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

// SkillPackageFile holds the single encoded value decoded from the response.
type SkillPackageFile struct {
	Metadata             map[string]any
	encoded              io.Reader
	checksum, size       any
	hasChecksum, hasSize bool
	max                  int64
}

func (p *SkillPackageFile) WriteTo(w io.Writer) (int64, error) {
	h := sha256.New()
	r := base64.NewDecoder(base64.StdEncoding, p.encoded)
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(r, p.max+1))
	if err != nil {
		var corrupt base64.CorruptInputError
		if errors.As(err, &corrupt) || errors.Is(err, io.ErrUnexpectedEOF) {
			return n, result.New("incompatible", i18n.T("Output field is not valid base64"))
		}
		return n, result.New("input", i18n.T("Unable to save decoded file"))
	}
	if n > p.max {
		return n, result.New("incompatible", i18n.T("Service response is too large"))
	}
	if p.hasChecksum && p.checksum != hex.EncodeToString(h.Sum(nil)) || p.hasSize && p.size != json.Number(strconv.FormatInt(n, 10)) {
		return n, result.New("incompatible", i18n.T("Downloaded Skill package differs from Core's checksum or size"))
	}
	return n, nil
}

func (c Client) applicationJSON(ctx context.Context, target Target, method, path string, body map[string]any, bare bool) (any, error) {
	return c.readApplicationJSON(ctx, target, method, path, body, applicationOptions{bare: bare})
}

func (c Client) readApplicationJSON(ctx context.Context, target Target, method, path string, body map[string]any, options applicationOptions) (any, error) {
	var reader io.Reader
	if method != http.MethodGet {
		var err error
		reader, err = encodeApplicationBody(body, options.document)
		if err != nil {
			return nil, err
		}
	}
	response, cancel, err := c.applicationRequest(ctx, target, method, path, reader, "application/json")
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer response.Body.Close()
	return decodeApplicationResponse(response, target, options)
}

func (c Client) OperationStream(ctx context.Context, target Target, identifier string, body map[string]any, emit func(any) error) error {
	if err := ValidateOperationID(identifier); err != nil {
		return err
	}
	reader, err := applicationBody(body)
	if err != nil {
		return err
	}
	response, cancel, err := c.applicationRequest(ctx, target, http.MethodPost, operationsPath+"/"+identifier+"/stream", reader, "application/json")
	if err != nil {
		return err
	}
	defer cancel()
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, err = applicationResponse(response, target, false)
		return err
	}
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		return result.New("incompatible", i18n.T("Operation did not return an SSE stream"))
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), maxResponseBytes)
	event, data := "", ""
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			if len(data)+len(line) > maxResponseBytes {
				return result.New("incompatible", i18n.T("SSE event is too large"))
			}
			data += strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ") + "\n"
			continue
		}
		if line != "" {
			continue
		}
		if event == "error" {
			failure := result.New("server", i18n.T("Streaming operation failed; inspect operation logs"))
			var detail struct {
				Code json.RawMessage `json:"code"`
			}
			if json.Unmarshal([]byte(data), &detail) == nil {
				failure.ServerCode = safeServerCode(detail.Code, target.secret())
			}
			return failure
		}
		if event == "done" {
			return nil
		}
		if data != "" {
			var value any
			decoder := json.NewDecoder(strings.NewReader(data))
			decoder.UseNumber()
			if decoder.Decode(&value) != nil {
				return result.New("incompatible", i18n.T("SSE event is not valid JSON"))
			}
			if err := emit(redactConnectionSecret(value, target.secret())); err != nil {
				return err
			}
		}
		event, data = "", ""
	}
	if scanner.Err() != nil {
		return transportError(ctx, scanner.Err())
	}
	return result.New("network", i18n.T("SSE stream disconnected before done; do not retry automatically"))
}

// ArtifactDownload streams authorized binary content without JSON or text conversion.
func (c Client) ArtifactDownload(ctx context.Context, target Target, identifier string, limit int64, destination io.Writer) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	path, err := resourcePath("/api/v1/artifacts", identifier)
	if err != nil {
		return 0, err
	}
	if limit < 1 || limit > MaxArtifactBytes || destination == nil {
		return 0, result.New("input", i18n.T("Invalid Artifact download limit or destination"))
	}
	response, cancel, err := c.applicationRequest(ctx, target, http.MethodGet, path+"/content?max_bytes="+strconv.FormatInt(limit, 10), nil, "")
	if err != nil {
		return 0, err
	}
	defer cancel()
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, err := applicationResponse(response, target, false)
		return 0, err
	}
	written, copyErr := io.Copy(destination, io.LimitReader(response.Body, limit+1))
	if copyErr != nil {
		callContext := ctx
		if response.Request != nil {
			callContext = response.Request.Context()
		}
		failure := transportError(callContext, copyErr)
		failure.HTTPStatus = response.StatusCode
		failure.RequestID = safeRequestID(response.Header.Get("X-Request-Id"), target.secret())
		return written, failure
	}
	if written > limit {
		failure := result.New("incompatible", i18n.T("Artifact content exceeds the download limit"))
		failure.Type, failure.HTTPStatus = "artifact_too_large", response.StatusCode
		failure.RequestID = safeRequestID(response.Header.Get("X-Request-Id"), target.secret())
		return written, failure
	}
	return written, nil
}
