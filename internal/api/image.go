package api

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

func (c Client) ImageDownload(ctx context.Context, target Target, key string, destination io.Writer) error {
	if key == "" || strings.ContainsAny(key, "\\\r\n") {
		return result.New("input", i18n.T("Invalid image key"))
	}
	segments := strings.Split(key, "/")
	for index, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return result.New("input", i18n.T("Invalid image key"))
		}
		segments[index] = url.PathEscape(segment)
	}
	response, cancel, err := c.applicationRequest(ctx, target, http.MethodGet, "/api/v1/files/image/"+strings.Join(segments, "/"), nil, "")
	if err != nil {
		return err
	}
	defer cancel()
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, err = applicationResponse(response, target, false)
		return err
	}
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	page := mediaType == "text/html" || mediaType == "application/xhtml+xml"
	jsonDocument := mediaType == "application/json" || strings.HasPrefix(mediaType, "application/") && strings.HasSuffix(mediaType, "+json")
	if response.StatusCode == http.StatusNoContent || response.StatusCode == http.StatusResetContent ||
		page || jsonDocument {
		return result.New("incompatible", i18n.T("Expected image data. Check that the endpoint is the Core service root URL."))
	}
	if _, err := io.Copy(destination, response.Body); err != nil {
		return result.New("network", i18n.T("Failed to read or write image"))
	}
	return nil
}
