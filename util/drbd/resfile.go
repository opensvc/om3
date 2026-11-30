package drbd

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
)

// The configuration files of the resources om makes, from its template: an
// "on <node> { ... node-id <n>; }" section per member, and a connection-mesh
// section naming them, which a member joining the resource is added to.

var (
	reOnSection = regexp.MustCompile(`(?m)^[ \t]*on[ \t]+(\S+)[ \t]*\{`)
	reNodeID    = regexp.MustCompile(`(?m)^[ \t]*node-id[ \t]+(\d+)[ \t]*;`)
	reMeshHosts = regexp.MustCompile(`(?m)^([ \t]*hosts\b)([^;]*);`)
	reMesh      = regexp.MustCompile(`(?m)^[ \t]*connection-mesh[ \t]*\{`)
	reMaxPeers  = regexp.MustCompile(`(?m)^# max-peers (\d+)\b`)
)

// ResMaxPeers returns the max-peers the members of the resource made their
// metadata with, as the comment its configuration starts with says, and
// false when it says none: the configuration of a resource made before om
// wrote it. The metadata takes room of the disk, which max-peers sizes: a
// member joining with another value has a data size of its own, which the
// members refuse when it is smaller than theirs.
func ResMaxPeers(b []byte) (int, bool) {
	m := reMaxPeers.FindSubmatch(b)
	if m == nil {
		return 0, false
	}
	i, err := strconv.Atoi(string(m[1]))
	return i, err == nil
}

// ResWithMaxPeers returns the configuration of a resource starting with the
// comment saying the max-peers of its members, unless it says one already.
func ResWithMaxPeers(b []byte, maxPeers int) []byte {
	if _, ok := ResMaxPeers(b); ok {
		return b
	}
	return append([]byte(fmt.Sprintf("# max-peers %d, the peer slots of the metadata of the members, which a node joining makes its own with\n", maxPeers)), b...)
}

// ResHosts returns the nodes the configuration of a resource has an on
// section of, in their order.
func ResHosts(b []byte) []string {
	l := make([]string, 0)
	for _, m := range reOnSection.FindAllSubmatch(b, -1) {
		l = append(l, string(m[1]))
	}
	return l
}

// ResHasHost says whether the configuration of a resource has an on section
// of the node.
func ResHasHost(b []byte, node string) bool {
	return slices.Contains(ResHosts(b), node)
}

// ResMissingHosts returns the nodes the configuration a has an on section of,
// and b has not: the members a write of b would drop.
func ResMissingHosts(a, b []byte) []string {
	l := make([]string, 0)
	for _, node := range ResHosts(a) {
		if !ResHasHost(b, node) {
			l = append(l, node)
		}
	}
	return l
}

// ResNextNodeID returns the least node-id the configuration of a resource
// gives no member, which a member joining takes: the ids of the members are
// the slots of their peers in the metadata, which a member keeps.
func ResNextNodeID(b []byte) int {
	used := make(map[int]bool)
	for _, m := range reNodeID.FindAllSubmatch(b, -1) {
		if i, err := strconv.Atoi(string(m[1])); err == nil {
			used[i] = true
		}
	}
	i := 0
	for used[i] {
		i++
	}
	return i
}

// ResAddHost returns the configuration of a resource with the on section of
// node, written before its connection-mesh section, and node in the hosts of
// the mesh. A configuration of no connection-mesh, as one of drbd 8, which
// connects two nodes alone, is refused.
func ResAddHost(b []byte, node, section string) ([]byte, error) {
	if ResHasHost(b, node) {
		return b, nil
	}
	s := string(b)
	loc := reMesh.FindStringIndex(s)
	if loc == nil {
		return nil, fmt.Errorf("the configuration has no connection-mesh section, which a node joining is added to")
	}
	s = s[:loc[0]] + section + s[loc[0]:]
	if !reMeshHosts.MatchString(s) {
		return nil, fmt.Errorf("the connection-mesh section has no hosts")
	}
	s = reMeshHosts.ReplaceAllString(s, "${1}${2} "+node+";")
	return []byte(s), nil
}
