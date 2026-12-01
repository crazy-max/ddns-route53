package wanip

import (
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsUnavailableError(t *testing.T) {
	t.Parallel()

	assert.True(t, isUnavailableError(errNoSuitableAddress))
	assert.True(t, isUnavailableError(fmt.Errorf("wrapped: %w", &net.DNSError{IsNotFound: true})))
	assert.False(t, isUnavailableError(errors.New("nope")))
}
