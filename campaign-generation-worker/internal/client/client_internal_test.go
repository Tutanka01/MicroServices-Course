package client

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The clients never use a proxy, whatever HTTP_PROXY says.
func TestNoProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:3128")
	b, err := newBase(DependencyFileService, "http://file-service:8080", Options{})
	require.NoError(t, err)
	transport, ok := b.http.Transport.(*http.Transport)
	require.True(t, ok)
	assert.Nil(t, transport.Proxy)
	assert.Equal(t, DefaultResponseHeaderTimeout, transport.ResponseHeaderTimeout)
	assert.Equal(t, DefaultResponseHeaderTimeout, b.callTimeout)
	assert.Equal(t, DefaultTransferTimeout, b.transferTimeout)
}
