//go:build windows

package wanip

import (
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/sys/windows"
)

func TestIsUnavailableErrno(t *testing.T) {
	t.Parallel()

	assert.True(t, isUnavailableErrno(fmt.Errorf("wrapped: %w", windows.WSAENETUNREACH)))
	assert.True(t, isUnavailableErrno(fmt.Errorf("wrapped: %w", windows.WSAEADDRNOTAVAIL)))
	assert.False(t, isUnavailableErrno(fmt.Errorf("wrapped: %w", windows.WSAEINVAL)))
}

func TestIsUnavailableDNSError(t *testing.T) {
	t.Parallel()

	assert.True(t, isUnavailableDNSError(&net.DNSError{IsNotFound: true}))
	assert.True(t, isUnavailableDNSError(&net.DNSError{Err: "getaddrinfow: " + windows.WSANO_DATA.Error()}))
	assert.True(t, isUnavailableDNSError(&net.DNSError{Err: "lookup foo: " + windows.WSAHOST_NOT_FOUND.Error()}))
	assert.False(t, isUnavailableDNSError(&net.DNSError{Err: "some other dns failure"}))
	assert.False(t, isUnavailableDNSError(nil))
}
