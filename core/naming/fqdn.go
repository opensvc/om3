package naming

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/opensvc/om3/v3/util/dnsname"
)

const regexStringRFC1123 = `^([a-zA-Z0-9]{1}[a-zA-Z0-9_-]{0,62})(\.[a-zA-Z0-9_]{1}[a-zA-Z0-9_-]{0,62})*?(\.[a-zA-Z]{1}[a-zA-Z0-9]{0,62})\.?$`

var regexRFC1123 = regexp.MustCompile(regexStringRFC1123)

type (
	FQDN struct {
		Path    Path
		Cluster string
	}
)

// IsValidFQDN verifies the string meets the RFC1123 requirements
func IsValidFQDN(s string) bool {
	return regexRFC1123.MatchString(s)
}

func NewFQDN(path Path, cluster string) *FQDN {
	return &FQDN{
		Path:    path,
		Cluster: cluster,
	}
}

// ParseFQDN returns the FQDN s says, <name>.<namespace>.<kind>.<zone>, the
// zone holding as many labels as it has, as prod1.dc1.example.com, and a
// final dot accepted. The zone is a name of labels.
func ParseFQDN(s string) (*FQDN, error) {
	l := strings.SplitN(strings.TrimSuffix(s, "."), ".", 4)
	if len(l) != 4 || slices.Contains(l, "") {
		return nil, fmt.Errorf("%s: an fqdn is <name>.<namespace>.<kind>.<zone>", s)
	}
	if err := dnsname.CheckHostname(l[3]); err != nil {
		return nil, fmt.Errorf("%s: the zone: %w", s, err)
	}
	p, err := NewPathFromStrings(l[1], l[2], l[0])
	if err != nil {
		return nil, err
	}
	return &FQDN{
		Path:    p,
		Cluster: l[3],
	}, nil
}

func (t FQDN) String() string {
	return fmt.Sprintf("%s.%s.%s.%s", t.Path.Name, t.Path.Namespace, t.Path.Kind, t.Cluster)
}

// Domain returns the domain part of the fqdn
func (t FQDN) Domain() string {
	return fmt.Sprintf("%s.%s.%s", t.Path.Namespace, t.Path.Kind, t.Cluster)
}

// MarshalText implements the json interface
func (t FQDN) MarshalText() ([]byte, error) {
	return []byte(t.String()), nil
}

// UnmarshalText implements the json interface
func (t *FQDN) UnmarshalText(b []byte) error {
	s := string(b)
	p, err := ParseFQDN(s)
	if err != nil {
		return err
	}
	t.Path = p.Path
	t.Cluster = p.Cluster
	return nil
}
