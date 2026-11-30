package httppolicy

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/danwakefield/fnmatch"
)

// T is the policy of the connections a node makes to the hosts a
// configuration names, against server side request forgery: two ordered
// lists, each read to its first rule matching.
//
// The source rules judge the url a configuration names, once: which content
// the node trusts. The endpoint rules judge the address of every
// connection, each redirect followed included: where the node connects.
// Each list ends with the rules of the package, DefaultSources and
// DefaultEndpoints, which a rule written before them overrides.
type T struct {
	sources   Rules
	endpoints Rules
}

// New returns the policy of the rules given, followed by the default ones.
func New(sources, endpoints Rules) *T {
	return &T{
		sources:   append(slices.Clone(sources), DefaultSources...),
		endpoints: append(slices.Clone(endpoints), DefaultEndpoints...),
	}
}

// Check validates the url a configuration names, for a download: the source
// rules judge the url, and the endpoint rules for UseFetch each address its
// host resolves to. It returns the address to connect to, and the port, for
// the connection to go nowhere else than where it was checked to.
func (t *T) Check(rawURL string) (ip net.IP, port string, err error) {
	ip, port, _, err = t.CheckSource(rawURL)
	return
}

// CheckSource is Check, also saying whether the redirects the url answers
// with may be followed: the source rule allowing it is not qualified
// noredirect.
func (t *T) CheckSource(rawURL string) (ip net.IP, port string, follow bool, err error) {
	return t.check(rawURL, true)
}

// CheckRedirect validates the target of a redirect served by a url Check
// accepted: its addresses are held to the endpoint rules, as every
// connection is, and its url is not held to the source rules. The source
// rules say which content the node trusts, by the url a configuration
// names; where that source keeps its content, as the storage a release
// download redirects to, is the source's to say. An address refused is
// refused whatever redirects to it.
func (t *T) CheckRedirect(rawURL string) (ip net.IP, port string, err error) {
	ip, port, _, err = t.check(rawURL, false)
	return
}

// Owners tells the addresses the cluster knows of, which the live nouns of
// the endpoint rules name. It is the object layer's to answer, from the
// view of the daemon: a util knows nothing of a cluster. It is asked only
// when the evaluation reaches a rule naming them, so the rules deciding
// first need nothing of the daemon, and an owner that can not be told is an
// error, which refuses the endpoint.
type Owners interface {
	// IsNode says whether the address is one of a cluster node.
	IsNode(addr netip.Addr) (bool, error)

	// IsObjectOf says whether the address is one an object of the
	// namespace publishes, one of any object when namespace is empty.
	IsObjectOf(addr netip.Addr, namespace string) (bool, error)
}

// Requester is what an endpoint a namespace chose is checked for: the
// namespace of the object naming it, a store or a registry, the namespaces
// its share names, and the owners of the addresses of the cluster.
type Requester struct {
	Namespace string
	Share     []string
	Owners    Owners

	// Rules are the endpoint rules of the namespace, which its
	// configuration says, read before the ones of the node.
	Rules Rules
}

// CheckAddresses validates the addresses of a connection made for use, and
// returns the one to connect to. Every address has to be allowed: a host
// resolving to an address refused is refused, whatever else it resolves to.
func (t *T) CheckAddresses(use string, ips []net.IP) (net.IP, error) {
	if t == nil {
		return nil, fmt.Errorf("unexpected validator")
	}
	return checkAddresses(use, ips, t.endpoints, nil)
}

// CheckNamespaceEndpoint validates the addresses of an endpoint a namespace
// chose, as the server of a registry or the url of a store of a namespace,
// connected to for use: by the rules of the namespace, then the endpoint
// rules written for the node, then DefaultNamespaceEndpoints, which refuse
// the nodes and the objects of the other namespaces, and allow what the
// cluster does not know of.
func (t *T) CheckNamespaceEndpoint(use string, ips []net.IP, req Requester) (net.IP, error) {
	if t == nil {
		return nil, fmt.Errorf("unexpected validator")
	}
	written := t.endpoints[:len(t.endpoints)-len(DefaultEndpoints)]
	rules := append(append(slices.Clone(req.Rules), written...), DefaultNamespaceEndpoints...)
	return checkAddresses(use, ips, rules, &req)
}

func checkAddresses(use string, ips []net.IP, rules Rules, req *Requester) (net.IP, error) {
	if len(ips) == 0 {
		return nil, fmt.Errorf("empty ip list provided")
	}
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return nil, fmt.Errorf("invalid address %s", ip)
		}
		for _, rule := range rules {
			if !rule.isFor(use) {
				continue
			}
			match, err := rule.matchesAddress(addr, req)
			if err != nil {
				return nil, fmt.Errorf("address %s: %w", ip, err)
			}
			if !match {
				continue
			}
			if !rule.Allow {
				return nil, fmt.Errorf("address %s refused by %s", ip, rule.describe(EndpointsKeyword))
			}
			break
		}
	}
	return ips[0], nil
}

func (t *T) check(rawURL string, checkURL bool) (ip net.IP, port string, follow bool, err error) {
	if t == nil {
		return nil, "", false, fmt.Errorf("unexpected validator")
	}

	parsedURL, err := parseRequestURL(rawURL)
	if err != nil {
		return nil, "", false, err
	}

	host := parsedURL.Hostname()
	if host == "" {
		return nil, "", false, fmt.Errorf("empty host")
	}
	var ips []net.IP
	ips, err = net.LookupIP(host)
	if err != nil {
		return nil, "", false, err
	}

	follow = true
	if checkURL {
		if follow, err = t.checkSource(parsedURL); err != nil {
			return nil, "", false, err
		}
	}

	if ip, err = t.CheckAddresses(UseFetch, ips); err != nil {
		return nil, "", false, fmt.Errorf("reject url with host=%s: %w", host, err)
	}
	port = parsedURL.Port()
	if port == "" {
		// set port based on the allowed URL scheme
		switch parsedURL.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		default:
			return nil, "", false, fmt.Errorf("can't detect port for unsupported scheme %s", parsedURL.Scheme)
		}
	}
	return ip, port, follow, nil
}

// checkSource judges the url by the first source rule matching it, and says
// whether the redirects it answers with may be followed.
func (t *T) checkSource(requestURL *url.URL) (bool, error) {
	normalizedURL := normalizeURL(requestURL)
	if normalizedURL == "" {
		return false, fmt.Errorf("invalid url scheme")
	}
	for _, rule := range t.sources {
		if !rule.Any && !fnmatch.Match(normalizePattern(rule.URL), normalizedURL, 0) {
			continue
		}
		if !rule.Allow {
			return false, fmt.Errorf("reject url %s: refused by %s", normalizedURL, rule.describe(SourcesKeyword))
		}
		return !rule.NoRedirect, nil
	}
	return false, fmt.Errorf("reject url %s: no source rule allows it", normalizedURL)
}

func parseRequestURL(rawURL string) (*url.URL, error) {
	unescapedURL, err := url.PathUnescape(rawURL)
	if err != nil {
		return nil, err
	}

	parsedURL, err := url.ParseRequestURI(unescapedURL)
	if err != nil {
		return nil, err
	}
	if parsedURL == nil {
		return nil, fmt.Errorf("nil url")
	}

	return parsedURL, nil
}

func normalizePattern(pattern string) string {
	if !strings.Contains(pattern, "://") {
		return pattern
	}

	u, err := url.Parse(pattern)
	if err != nil {
		return pattern
	}

	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		default:
			return pattern
		}
	}

	normalizedPath := path.Clean(u.Path)
	if normalizedPath == "." {
		normalizedPath = "/"
	} else if !strings.HasPrefix(normalizedPath, "/") {
		normalizedPath = "/" + normalizedPath
	}

	return fmt.Sprintf("%s://%s:%s%s", u.Scheme, u.Hostname(), port, normalizedPath)
}

func normalizeURL(u *url.URL) string {
	scheme := u.Scheme
	host := u.Hostname()
	port := u.Port()

	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		default:
			return ""
		}
	}

	normalizedPath := path.Clean(u.Path)
	if normalizedPath == "." {
		normalizedPath = "/"
	} else if !strings.HasPrefix(normalizedPath, "/") {
		normalizedPath = "/" + normalizedPath
	}

	return fmt.Sprintf("%s://%s:%s%s", scheme, host, port, normalizedPath)
}
