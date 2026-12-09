package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRunArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	assert.Equal(t, 2, run([]string{"-unknown"}, &stdout, &stderr))

	stderr.Reset()
	assert.Equal(t, 1, run([]string{"-addr", "127.0.0.1:99999"}, &stdout, &stderr), "invalid port")
	assert.NotEmpty(t, stderr.String())
}
