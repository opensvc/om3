package netif

import "net"

// IsLocalAddr says whether an interface of the host holds the address s, as
// the address of a cluster nameserver the node runs. A variable for the
// tests.
var IsLocalAddr = func(s string) bool {
	ip := net.ParseIP(s)
	if ip == nil {
		return false
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if local, _, err := net.ParseCIDR(addr.String()); err == nil && local.Equal(ip) {
			return true
		}
	}
	return false
}

// LocalFirst returns the addresses, the ones an interface of the host holds
// first, each part in its order.
func LocalFirst(addrs []string) []string {
	local, others := SplitLocal(addrs)
	return append(local, others...)
}

// SplitLocal returns the addresses an interface of the host holds, and the
// others, each part in its order.
func SplitLocal(addrs []string) (local, others []string) {
	local = make([]string, 0, len(addrs))
	others = make([]string, 0, len(addrs))
	for _, addr := range addrs {
		if IsLocalAddr(addr) {
			local = append(local, addr)
		} else {
			others = append(others, addr)
		}
	}
	return local, others
}
