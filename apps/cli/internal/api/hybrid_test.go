package qurlapi

import (
	"net/http"
	"testing"

	"github.com/layervai/qurl-go/hybridhttp"
)

func TestManagedTransport(t *testing.T) {
	for _, client := range []*http.Client{newTransport(&Config{}).next, previewUploadHTTPClient()} {
		if _, ok := client.Transport.(hybridhttp.Transport); !ok {
			t.Fatalf("unexpected default transport %T", client.Transport)
		}
	}
}
