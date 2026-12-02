package rescontainer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/util/netif"
)

type (
	// ResolvConf is the resolver configuration handed to a container.
	ResolvConf struct {
		// Nameservers are written one "nameserver" line each, in order.
		Nameservers []string

		// Searches are written as the single "search" line, in order.
		Searches []string

		// Options are written as the single "options" line, in order.
		Options []string
	}
)

// ResolvConfOptions are the resolver options a container is given.
//
// The queries go over udp, edns0 allowing large answers, and a truncated one
// is asked again over tcp by the resolver itself. A nameserver whose process
// is down answers udp with a port unreachable, so the next one is asked at
// once, and a nameserver whose node is down costs the timeout. use-vc, which
// forced tcp, made the latter wait for the connection to give up, the syn
// retried for over a minute, glibc applying no timeout to the connect.
//
// The timeout is the wait for a nameserver with glibc, and for the whole
// lookup with musl, which asks all the nameservers at once: 1s would fail a
// recursion slower than that, a cold one to an external domain.
var ResolvConfOptions = []string{"ndots:2", "edns0", "timeout:2", "attempts:2"}

// MaxNameservers is the number of nameservers a resolver reads. glibc and musl
// both stop at MAXNS, and the lines past it are dead weight in the file.
//
// The search list is not capped the same way: the implementations disagree on
// its limit, glibc counting domains and musl counting bytes, so the file says
// what was asked and each resolver applies its own rule.
const MaxNameservers = 3

// SearchDomains returns the search list of an object, which is its domain and
// each of the parents of that domain.
//
// The domain of "root/svc/svc1" in cluster "clu" is "root.svc.clu", so a name
// is looked up in the namespace of the object, then in its kind, then in the
// cluster. The extra domains come first, so a configured one wins.
func SearchDomains(objectDomain string, extra []string) []string {
	l := make([]string, 0, len(extra)+3)
	l = append(l, extra...)
	for domain := objectDomain; domain != ""; {
		l = append(l, domain)
		_, parent, found := strings.Cut(domain, ".")
		if !found {
			break
		}
		domain = parent
	}
	return l
}

// NetNSAddresser is implemented by the ip resources configuring an address in
// the network namespace of a container: the resource whose namespace it is,
// and the nameservers reachable from the network the address is on, none when
// the network names none.
type NetNSAddresser interface {
	RID() string
	NetNSResource() string
	NetworkNameservers() []string
}

// NetworkNameservers returns the nameservers of the networks the addresses of
// a network namespace are on, the ones of each address in turn, once: the
// nameservers of the cluster may not be reachable from them.
func NetworkNameservers(netns string, addrs []NetNSAddresser) []string {
	l := make([]string, 0)
	for _, a := range addrs {
		if a.NetNSResource() != netns {
			continue
		}
		for _, ns := range a.NetworkNameservers() {
			if !slices.Contains(l, ns) {
				l = append(l, ns)
			}
		}
	}
	return l
}

// Nameservers returns the nameservers of a container: the ones of the cluster,
// the one the node runs first, then the extra ones its configuration adds.
//
// The order is not a preference, it is what makes both work. A resolver tries
// the nameservers in order and moves to the next only when one does not
// answer: a name it is told does not exist is an answer. So a nameserver that
// does not serve the cluster zone, asked first, would answer NXDOMAIN for
// every object of the cluster and the search would stop there.
//
// The nameserver of the node, an address of cluster.dns an interface of the
// host holds, comes first: the record of an instance started on the node is
// the one it answers first, which wait_dns waits for, and it is among the
// ones a resolver reads, however many cluster.dns lists.
func Nameservers(cluster, extra []string) []string {
	l := make([]string, 0, len(cluster)+len(extra))
	l = append(l, netif.LocalFirst(cluster)...)
	l = append(l, extra...)
	return l
}

// WrittenNameservers returns the nameservers the file holds: the first ones
// named, as many as a resolver reads.
func (t ResolvConf) WrittenNameservers() []string {
	if len(t.Nameservers) > MaxNameservers {
		return t.Nameservers[:MaxNameservers]
	}
	return t.Nameservers
}

// String returns the file content.
func (t ResolvConf) String() string {
	var sb strings.Builder
	if len(t.Searches) > 0 {
		sb.WriteString("search " + strings.Join(t.Searches, " ") + "\n")
	}
	for _, nameserver := range t.WrittenNameservers() {
		sb.WriteString("nameserver " + nameserver + "\n")
	}
	if len(t.Options) > 0 {
		sb.WriteString("options " + strings.Join(t.Options, " ") + "\n")
	}
	return sb.String()
}

// IsZero returns true when the resolver configuration names no nameserver,
// and the container is better left with the resolver its engine gives it.
//
// A search list alone is no resolver: the domains of an object are the ones
// the cluster dns serves, so without a nameserver they name nothing, and a
// file holding them alone leaves the container resolving no name at all,
// where the engine would have given it the nameservers of the host.
func (t ResolvConf) IsZero() bool {
	return len(t.Nameservers) == 0
}

// WriteResolvConf writes the resolver configuration to path and returns it.
//
// The file is written where a container mounts it from, and the container
// reads it for as long as it runs: a container adapts to a cluster layout
// change by being restarted, which is when this is written again.
func WriteResolvConf(path string, resolvConf ResolvConf) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return "", fmt.Errorf("resolv.conf dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(resolvConf.String()), 0644); err != nil {
		return "", fmt.Errorf("resolv.conf: %w", err)
	}
	return path, nil
}
