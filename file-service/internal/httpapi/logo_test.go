package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/auth"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

var jpegImage = append([]byte("\xff\xd8\xff\xe0"), bytes.Repeat([]byte{0x11}, 64)...)

// logoRequest builds a logo upload as the browser sends it.
func logoRequest(t *testing.T, query, contentType string, body []byte, token string) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/files/logos"+query, bytes.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func TestUploadLogo(t *testing.T) {
	api := newTestAPI(t)
	token := api.userJWT(t, userA, companyA, "marketing_user")

	w := api.do(logoRequest(t, "?filename=logo.png", "image/png", pngImage, token))

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	got := decodeJSON[storedFile](t, w)
	if got.Kind != domain.KindLogo || got.CompanyID != companyA || got.ContentType != domain.TypePNG || got.SHA256 != sha256Hex(pngImage) {
		t.Errorf("stored logo = %+v", got)
	}
	f, err := api.store.Get(context.Background(), companyA, got.FileID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if f.UploadedBy != userA || f.Filename != "logo.png" || f.Labels != (domain.Labels{}) {
		t.Errorf("row = %+v, want it uploaded by the user, without labels", f)
	}

	// What auth-company does next: check the logoFileId of its company.
	ref := api.get(t, http.MethodGet, referencePath(got.FileID, companyA), nil)
	if ref.Code != http.StatusOK || decodeJSON[fileMetadata](t, ref).Kind != domain.KindLogo {
		t.Errorf("reference: status = %d, body = %s", ref.Code, ref.Body)
	}

	// JPEG is accepted too, and a second logo is a new file (no deduplication).
	w = api.do(logoRequest(t, "", "image/jpeg", jpegImage, token))
	if w.Code != http.StatusCreated || decodeJSON[storedFile](t, w).FileID == got.FileID {
		t.Errorf("second logo: status = %d, body = %s", w.Code, w.Body)
	}
}

// The company is the one of the token, whatever the request says.
func TestUploadLogoIgnoresCompanyInQuery(t *testing.T) {
	api := newTestAPI(t)
	token := api.userJWT(t, userA, companyA, "marketing_user")

	w := api.do(logoRequest(t, "?companyId="+companyB+"&kind=asset&taskId=t&run=1&campaignId=c", "image/png", pngImage, token))

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	got := decodeJSON[storedFile](t, w)
	if got.CompanyID != companyA || got.Kind != domain.KindLogo {
		t.Errorf("stored as company %q, kind %q", got.CompanyID, got.Kind)
	}
	if _, err := api.store.Get(context.Background(), companyB, got.FileID); err == nil {
		t.Error("the logo landed in the company named in the query")
	}
}

func TestUploadLogoRejected(t *testing.T) {
	api := newTestAPI(t)
	user := api.userJWT(t, userA, companyA, "marketing_user")
	admin := api.userJWT(t, userA, auth.PlatformCompanyID, "platform_admin")
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	gif := []byte("GIF89a\x01\x00\x01\x00")
	length := func(n int64) *int64 { return &n }

	tests := []struct {
		name        string
		contentType string
		body        []byte
		token       string
		length      *int64
		status      int
		code        domain.Code
	}{
		{"no token", "image/png", pngImage, "", nil, 401, domain.CodeInvalidToken},
		{"garbage token", "image/png", pngImage, "abc", nil, 401, domain.CodeInvalidToken},
		{"platform admin", "image/png", pngImage, admin, nil, 403, domain.CodeInsufficientRole},
		{"SVG", "image/svg+xml", svg, user, nil, 415, domain.CodeUnsupportedType},
		{"GIF", "image/gif", gif, user, nil, 415, domain.CodeUnsupportedType},
		{"SVG declared as PNG", "image/png", svg, user, nil, 415, domain.CodeUnsupportedType},
		{"WebP is for assets only", "image/webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), user, nil, 415, domain.CodeUnsupportedType},
		{"3 MiB", "image/png", pngImage, user, length(3 * domain.MiB), 413, domain.CodeFileTooLarge},
		{"no Content-Length", "image/png", pngImage, user, length(-1), 411, domain.CodeLengthRequired},
		{"empty", "image/png", []byte{}, user, nil, 400, domain.CodeValidation},
		{"no Content-Type", "", pngImage, user, nil, 400, domain.CodeValidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := logoRequest(t, "", tt.contentType, tt.body, tt.token)
			if tt.length != nil {
				r.ContentLength = *tt.length
			}
			wantError(t, api.do(r), tt.status, tt.code)
			if keys := api.objects.Keys(); len(keys) != 0 {
				t.Errorf("objects stored: %v", keys)
			}
		})
	}
}

// The public route is reached through Traefik: forwarded headers are normal there.
func TestUploadLogoThroughTheGateway(t *testing.T) {
	api := newTestAPI(t)
	r := logoRequest(t, "", "image/png", pngImage, api.userJWT(t, userA, companyA, "marketing_user"))
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	r.Header.Set("X-Forwarded-Host", "brightfield.example")

	if w := api.do(r); w.Code != http.StatusCreated {
		t.Errorf("status = %d, body = %s", w.Code, w.Body)
	}
}

// A client announces a body and sends none. The refusal must not wait for
// that body: net/http would otherwise try to read it before answering.
func TestRefusalDoesNotWaitForTheBody(t *testing.T) {
	api := newTestAPI(t)
	addr := serveTestAPI(t, api)

	for name, request := range map[string]string{
		"logo without token": "POST /api/v1/files/logos HTTP/1.1\r\nHost: x\r\nContent-Type: image/png\r\nContent-Length: 100000\r\n\r\n",
		"upload with a bad kind": "POST /internal/v1/files?companyId=" + companyA + "&kind=video HTTP/1.1\r\nHost: x\r\n" +
			"Content-Type: text/markdown\r\nContent-Length: 100000\r\n\r\n",
		"unknown route": "POST /api/v1/files/nothing HTTP/1.1\r\nHost: x\r\nContent-Length: 100000\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			var d net.Dialer
			conn, err := d.DialContext(t.Context(), "tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer func() { _ = conn.Close() }()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := conn.Write([]byte(request)); err != nil {
				t.Fatalf("write: %v", err)
			}

			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("no answer while the body is pending: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode < 400 || !resp.Close {
				t.Errorf("status = %d, Connection: close = %v; want an error that closes the connection", resp.StatusCode, resp.Close)
			}
		})
	}
}
