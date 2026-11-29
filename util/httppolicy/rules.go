package httppolicy

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

type (
	// Rule is a rule of a list: its verb, what it names, and for an
	// endpoint rule, the uses it is for.
	//
	// The first rule of a list matching what is judged decides it.
	Rule struct {
		// Allow is the verb: allow, or deny.
		Allow bool

		// Any is a rule matching everything, as "deny any".
		Any bool

		// URL is the pattern of a source rule, as "allow url
		// https://mirror.example.com/*".
		URL string

		// NoRedirect is a source rule allowing the url, and no redirect
		// it answers with: "allow url https://mirror.example.com/*
		// noredirect".
		NoRedirect bool

		// Prefix is the address range of an endpoint rule, as "allow
		// address 10.0.5.0/24".
		Prefix netip.Prefix

		// Live is the noun of an endpoint rule naming addresses the
		// cluster knows of, resolved at each check: LiveCluster,
		// LiveNamespace, LiveShare or LiveObjects. See Owners.
		Live string

		// Namespace is the namespace of a LiveNamespace rule, "." for
		// the one of the object the endpoint is checked for.
		Namespace string

		// For is the uses an endpoint rule is for, all of them when
		// empty: "allow address 10.20.0.0/24 for iscsi nvmet".
		For []string

		// Text is the rule as written, words separated by a space.
		Text string

		// Line is the line of the keyword value the rule is written on,
		// 0 for a rule ending every list, which no keyword writes.
		Line int

		// Keyword is the keyword the rule is written in.
		Keyword string
	}

	// Rules is an ordered list of rules.
	Rules []Rule

	// listKind is what a list judges, and so the nouns its rules take.
	listKind int
)

const (
	listSources listKind = iota
	listEndpoints
)

const (
	verbAllow = "allow"
	verbDeny  = "deny"

	nounAny     = "any"
	nounURL     = "url"
	nounAddress = "address"

	qualifierFor        = "for"
	qualifierNoRedirect = "noredirect"
)

// The nouns of the endpoint rules naming addresses the cluster knows of.
const (
	// LiveCluster is the addresses of the cluster nodes.
	LiveCluster = "cluster"

	// LiveNamespace is the addresses of the objects of a namespace,
	// "namespace ." the one of the object the endpoint is checked for.
	LiveNamespace = "namespace"

	// LiveShare is the addresses of the objects of the namespaces the
	// share of the object the endpoint is checked for names, * left out:
	// the consent already given between those namespaces.
	LiveShare = "share"

	// LiveObjects is the addresses of every object of the cluster.
	LiveObjects = "objects"
)

// The uses an endpoint rule is for, what a connection of the node is made
// for.
const (
	// UseFetch is a download of a url a configuration names, as the
	// source of a key or the image of a virtual machine.
	UseFetch = "fetch"

	UseSFTP     = "sftp"
	UseS3       = "s3"
	UseISCSI    = "iscsi"
	UseNVMeT    = "nvmet"
	UseCeph     = "ceph"
	UseRegistry = "registry"
)

// Uses is the uses an endpoint rule may be for, in the order an error lists
// them.
var Uses = []string{UseFetch, UseSFTP, UseS3, UseISCSI, UseNVMeT, UseCeph, UseRegistry}

const (
	// SourcesKeyword is the keyword of the source rules.
	SourcesKeyword = "node.source_rules"

	// EndpointsKeyword is the keyword of the endpoint rules.
	EndpointsKeyword = "node.endpoint_rules"
)

// ParseSources returns the source rules of the value of a keyword: a rule
// per line, "allow url <pattern>", "deny url <pattern>", "allow any" or
// "deny any", an allow optionally followed by "noredirect", for the url to
// be fetched without following a redirect.
//
// A value written on one line, as a command sets it, holds several rules: a
// verb starts a rule, so "allow url https://a/* deny any" is two. An error
// names the keyword and the line.
func ParseSources(keyword, value string) (Rules, error) {
	return parse(keyword, listSources, value)
}

// ParseEndpoints returns the endpoint rules of the value of a keyword: a
// rule per line, "allow address <address or range>", "deny address
// <address or range>", "allow any" or "deny any", each with an optional
// "for <use>...", as ParseSources reads its value.
func ParseEndpoints(keyword, value string) (Rules, error) {
	return parse(keyword, listEndpoints, value)
}

func parse(keyword string, kind listKind, value string) (Rules, error) {
	rules := make(Rules, 0)
	n := 0
	for _, line := range strings.Split(value, "\n") {
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		n++
		for len(words) > 0 {
			rule, rest, err := parseRule(kind, words)
			if err != nil {
				return nil, fmt.Errorf("%s line %d: %w", keyword, n, err)
			}
			rule.Line = n
			rule.Keyword = keyword
			rule.Text = strings.Join(words[:len(words)-len(rest)], " ")
			rules = append(rules, rule)
			words = rest
		}
	}
	return rules, nil
}

func isVerb(s string) bool {
	return s == verbAllow || s == verbDeny
}

// parseRule returns the rule the words start with, and the words after it.
func parseRule(kind listKind, words []string) (Rule, []string, error) {
	var rule Rule
	text := strings.Join(words, " ")
	refuse := func(format string, a ...any) (Rule, []string, error) {
		return Rule{}, nil, fmt.Errorf("%q: %s", text, fmt.Sprintf(format, a...))
	}
	switch words[0] {
	case verbAllow:
		rule.Allow = true
	case verbDeny:
	default:
		return refuse("a rule starts with allow or deny")
	}
	if len(words) < 2 {
		return refuse("expected what the rule names after %s", words[0])
	}
	noun, rest := words[1], words[2:]
	arg := func(example string) (string, error) {
		if len(rest) == 0 || isVerb(rest[0]) || rest[0] == qualifierFor || rest[0] == qualifierNoRedirect {
			return "", fmt.Errorf("%q: expected %s", text, example)
		}
		s := rest[0]
		rest = rest[1:]
		return s, nil
	}
	switch {
	case noun == nounAny:
		rule.Any = true
	case noun == nounURL && kind == listSources:
		s, err := arg("a url pattern, as allow url https://mirror.example.com/*")
		if err != nil {
			return Rule{}, nil, err
		}
		rule.URL = s
	case noun == nounAddress && kind == listEndpoints:
		s, err := arg("an address or a range, as allow address 10.0.5.0/24")
		if err != nil {
			return Rule{}, nil, err
		}
		prefix, err := parsePrefix(s)
		if err != nil {
			return refuse("%s is no address and no range, as 10.0.5.1, 10.0.5.0/24 or fd00::/8", s)
		}
		rule.Prefix = prefix
	case kind == listEndpoints && (noun == LiveCluster || noun == LiveShare || noun == LiveObjects):
		rule.Live = noun
	case kind == listEndpoints && noun == LiveNamespace:
		s, err := arg("a namespace, as namespace ns1, or namespace . for the one of the object")
		if err != nil {
			return Rule{}, nil, err
		}
		rule.Live, rule.Namespace = noun, s
	case kind == listSources:
		return refuse("a source rule names url <pattern> or any")
	default:
		return refuse("an endpoint rule names address <address or range>, cluster, namespace <namespace>, share, objects or any")
	}
	if kind == listSources && len(rest) > 0 && rest[0] == qualifierNoRedirect {
		if !rule.Allow {
			return refuse("noredirect qualifies an allow: a url denied is not fetched")
		}
		rule.NoRedirect = true
		rest = rest[1:]
	}
	if kind == listEndpoints && len(rest) > 0 && rest[0] == qualifierFor {
		rest = rest[1:]
		for len(rest) > 0 && !isVerb(rest[0]) {
			if !slices.Contains(Uses, rest[0]) {
				return refuse("%s is no use, expected one of %s", rest[0], strings.Join(Uses, ", "))
			}
			rule.For = append(rule.For, rest[0])
			rest = rest[1:]
		}
		if len(rule.For) == 0 {
			return refuse("expected a use after for, one of %s", strings.Join(Uses, ", "))
		}
	}
	if len(rest) > 0 && !isVerb(rest[0]) {
		return refuse("unexpected %s", rest[0])
	}
	return rule, rest, nil
}

// parsePrefix reads an address range, or an address as the range holding it
// alone.
func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()), nil
}

// isFor says whether the rule applies to a connection made for use.
func (t Rule) isFor(use string) bool {
	return len(t.For) == 0 || slices.Contains(t.For, use)
}

// matchesAddress says whether the endpoint rule matches the address, an
// ipv4 address mapped in ipv6 read as the ipv4 address it maps, the live
// nouns resolved for the requester. A live noun with no owners to resolve it
// is an error: the rule is not judged unknown.
func (t Rule) matchesAddress(addr netip.Addr, req *Requester) (bool, error) {
	addr = addr.Unmap()
	switch {
	case t.Any:
		return true, nil
	case t.Live == "":
		return t.Prefix.Contains(addr), nil
	case req == nil || req.Owners == nil:
		return false, fmt.Errorf("%q names addresses of the cluster, which are not known here", t.Text)
	}
	switch t.Live {
	case LiveCluster:
		return req.Owners.IsNode(addr)
	case LiveObjects:
		return req.Owners.IsObjectOf(addr, "")
	case LiveShare:
		for _, ns := range req.Share {
			if ns == "*" || ns == req.Namespace {
				continue
			}
			if ok, err := req.Owners.IsObjectOf(addr, ns); err != nil || ok {
				return ok, err
			}
		}
		return false, nil
	default:
		ns := t.Namespace
		if ns == "." {
			ns = req.Namespace
		}
		if ns == "" {
			return false, nil
		}
		return req.Owners.IsObjectOf(addr, ns)
	}
}

// describe is the rule as an error names it.
func (t Rule) describe(keyword string) string {
	if t.Line == 0 {
		return fmt.Sprintf("%q, a rule ending every %s list", t.Text, keyword)
	}
	if t.Keyword != "" {
		keyword = t.Keyword
	}
	return fmt.Sprintf("%q, %s line %d", t.Text, keyword, t.Line)
}

// mustParse returns the rules of a value the package writes itself.
func mustParse(kind listKind, value string) Rules {
	rules, err := parse("", kind, value)
	if err != nil {
		panic(err)
	}
	for i := range rules {
		rules[i].Line = 0
	}
	return rules
}

// DefaultSources is the source rules ending every list: what the opensvc
// organization publishes, the files of its repositories and the assets of
// their releases, as a template seeds its keys from, then no other url.
var DefaultSources = mustParse(listSources, `
allow url https://raw.githubusercontent.com/opensvc/*
allow url https://github.com/opensvc/*/releases/*
deny any
`)

// DefaultNamespaceEndpoints is the endpoint rules ending the list of an
// endpoint a namespace chose, a store or a registry of a namespace: the
// loopback, unspecified, link-local and multicast addresses, the cluster
// nodes and the objects of the other namespaces are refused, the objects of
// the namespace and of the namespaces its share names allowed, and any
// address the cluster does not know of allowed, a server of another site or
// cluster included.
var DefaultNamespaceEndpoints = mustParse(listEndpoints, `
deny address 127.0.0.0/8
deny address 0.0.0.0/8
deny address 169.254.0.0/16
deny address 224.0.0.0/4
deny address ::1/128
deny address ::/128
deny address fe80::/10
deny address ff00::/8
deny cluster
allow namespace .
allow share
deny objects
allow any
`)

// DefaultEndpoints is the endpoint rules ending every list: the loopback,
// private, link-local, shared and documentation ranges are refused, any
// other address allowed.
var DefaultEndpoints = mustParse(listEndpoints, `
deny address 127.0.0.0/8
deny address 10.0.0.0/8
deny address 172.16.0.0/12
deny address 192.168.0.0/16
deny address 169.254.0.0/16
deny address 100.64.0.0/10
deny address 192.0.2.0/24
deny address 198.51.100.0/24
deny address 203.0.113.0/24
deny address ::1/128
deny address fe80::/10
deny address fc00::/7
deny address ff00::/8
allow any
`)
