package qurlapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/layervai/qurl-go/qurl"
)

// SetBrandColor sets an account-wide page or logo background. A nil preset keeps the existing theme.
func SetBrandColor(ctx context.Context, cfg *Config, logo bool, color string, theme *string) error {
	c, err := newAccountClient(cfg)
	if err != nil {
		return err
	}
	path := "/v1/me/publisher/page/background"
	if logo {
		path = "/v1/me/publisher/logo/background"
	}
	reply, err := c.doREST(ctx, http.MethodPut, path, struct {
		Background string  `json:"background"`
		Theme      *string `json:"page_theme,omitempty"`
	}{color, theme})
	if err != nil {
		return err
	}
	if reply.status != http.StatusNoContent {
		return reply.problem()
	}
	return nil
}

// UploadBrandLogo reserves one upload and sends only the signed headers to storage.
func UploadBrandLogo(ctx context.Context, cfg *Config, path string) error {
	c, err := newAccountClient(cfg)
	if err != nil {
		return err
	}
	file, err := os.Open(path) // #nosec G304 -- The owner selects the local image.
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	// TODO(upstream-contract): PublisherLogoUploadRequest in qurl-service.
	const maxSize = 1 << 20
	if !stat.Mode().IsRegular() || stat.Size() < 1 || stat.Size() > maxSize {
		return errors.New("choose a nonempty logo file of at most 1 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != stat.Size() {
		return errors.New("logo size changed during upload")
	}
	typ := http.DetectContentType(data)
	switch typ {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return errors.New("choose a PNG, JPEG or WebP logo")
	}
	reply, err := c.doRESTOnce(ctx, http.MethodPost, "/v1/me/publisher/logo/uploads", map[string]any{"content_type": typ, "content_length": len(data)})
	if err != nil {
		return err
	}
	if reply.status != http.StatusOK {
		return reply.problem()
	}
	var env struct {
		Data struct {
			URL     string            `json:"upload_url"`
			Headers map[string]string `json:"headers"`
		} `json:"data"`
	}
	if json.Unmarshal(reply.body, &env) != nil || env.Data.Headers == nil {
		return errors.New("invalid logo upload response")
	}
	form := qurl.PreviewUploadForm{URL: env.Data.URL, Headers: env.Data.Headers}
	if err := sendPreviewFile(ctx, previewUploadHTTPClient(), &form, bytes.NewReader(data), stat.Size()); err != nil {
		return errors.New("publisher logo upload failed; check your network and request a new upload")
	}
	return nil
}
