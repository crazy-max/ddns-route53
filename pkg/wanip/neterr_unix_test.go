//go:build !windows

package wanip

import (
	"fmt"
	"net"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsUnavailableErrno(t *testing.T) {
	t.Parallel()

	assert.True(t, isUnavailableErrno(fmt.Errorf("wrapped: %w", syscall.ENETUNREACH)))
	assert.True(t, isUnavailableErrno(fmt.Errorf("wrapped: %w", syscall.EADDRNOTAVAIL)))
	assert.False(t, isUnavailableErrno(fmt.Errorf("wrapped: %w", syscall.EINVAL)))
}

func TestIsUnavailableDNSError(t *testing.T) {
	t.Parallel()

	assert.True(t, isUnavailableDNSError(&net.DNSError{IsNotFound: true}))
	assert.False(t, isUnavailableDNSError(&net.DNSError{IsNotFound: false}))
	assert.False(t, isUnavailableDNSError(nil))
}
