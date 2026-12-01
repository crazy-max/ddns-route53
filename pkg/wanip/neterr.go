package wanip

import (
	"errors"
	"net"
)

var errNoSuitableAddress = errors.New("no suitable address found for interface")

func isUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errNoSuitableAddress) || isUnavailableErrno(err) {
		return true
	}
	dnsErr, ok := errors.AsType[*net.DNSError](err)
	return ok && isUnavailableDNSError(dnsErr)
}
