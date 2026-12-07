// Package correlationid is a Traefik middleware plugin, run by Yaegi from /plugins-local.
// It gives every request an X-Correlation-ID: a valid one sent by the client is kept,
// anything else is replaced by a new UUID v4. Only the request is changed: the services
// echo the header in their answers, and the access log of the gateway records it.
package correlationid

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxLength and allowed are the Campaign Manager's rule, so a service never replaces an ID
// that the gateway kept.
const (
	maxLength = 64
	allowed   = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"
)

// Config is the configuration of the middleware in dynamic/middlewares.yml.
type Config struct {
	HeaderName string `json:"headerName,omitempty"`
}

// CreateConfig returns the default configuration.
func CreateConfig() *Config {
	return &Config{HeaderName: "X-Correlation-ID"}
}

// CorrelationID is the middleware.
type CorrelationID struct {
	next   http.Handler
	header string
}

// New builds the middleware.
func New(_ context.Context, next http.Handler, config *Config, _ string) (http.Handler, error) {
	if config.HeaderName == "" {
		return nil, fmt.Errorf("correlationid: headerName is empty")
	}
	return &CorrelationID{next: next, header: http.CanonicalHeaderKey(config.HeaderName)}, nil
}

func (c *CorrelationID) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	id := req.Header.Get(c.header)
	if !Valid(id) {
		id = NewID()
	}
	// Set, not Add: the service gets exactly one value, even if the client sent several.
	req.Header.Set(c.header, id)
	c.next.ServeHTTP(rw, req)
}

// Valid reports whether id can be kept: 1 to 64 letters, digits, - or _.
// It rejects line breaks and separators, so an ID cannot inject fields into the logs.
func Valid(id string) bool {
	if id == "" || len(id) > maxLength {
		return false
	}
	// A lookup in a string, not a switch with several conditions per case: Yaegi (the
	// interpreter Traefik runs plugins with) got that switch wrong and refused every ID.
	for i := 0; i < len(id); i++ {
		if strings.IndexByte(allowed, id[i]) < 0 {
			return false
		}
	}
	return true
}

// NewID returns a random UUID v4.
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on Linux; even so, never leave a request without an ID.
		return "gw-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
