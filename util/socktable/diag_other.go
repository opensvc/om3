//go:build !linux

package socktable

import (
	"errors"
	"net/netip"
)

var errNotFound = errors.New("no such socket")

// diagOwner is a lookup by sock_diag, which only Linux has: the socket
// tables are read instead.
func diagOwner(network string, client, server netip.AddrPort) (uint32, error) {
	return 0, errors.ErrUnsupported
}
