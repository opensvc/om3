// Package claim is a namespace's claim on a cluster resource.
//
// A namespace consumes things the cluster owns and its peers share: the space
// of a pool, the addresses of a network. A claim says which resource, and how
// much of it the namespace may take:
//
//	[claim#1]
//	type = pool
//	name = dirquota
//	limit = 250m
//
//	[claim#2]
//	type = network
//	name = backend2
//	limit = 10
//
//	[claim#3]
//	type = cpu
//	limit = 800%
//	default = 50%
//
//	[claim#4]
//	type = memory
//	limit = 16g
//	default = 512m
//
// A cpu or memory claim names nothing: there is one compute of the cluster,
// and the claim is on the caps the objects of the namespace run with.
// The limit is expressed in the unit of the resource, so reading it is left to
// the package that hands that resource out. What is common is where the claim
// is declared and how it is found, which is this package.
package claim

import (
	"strings"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/file"
	"github.com/opensvc/om3/v3/util/key"
)

// Limit is the limit a namespace declares on a cluster resource, and whether
// it declares one at all.
//
// It is read from the namespace configuration on this node, and never over the
// api: taking a share of a cluster resource is a common thing to do and most
// namespaces claim nothing, so it must not wait on a daemon to find that out.
// A namespace configuration is present on every cluster node, so there is
// nothing to ask a peer for.
//
// A namespace whose configuration this node does not hold is read as claiming
// nothing.
func Limit(namespace, claimType, name string) (string, bool, error) {
	return lookup(namespace, claimType, name, "limit")
}

// Default is the cap a namespace gives the containers of its objects that say
// none, on a compute claim, and whether it gives one at all.
//
// A claim on the cpu or the memory counts the caps of the objects, and a
// container capped by nothing counts as taking without bound, which no claim
// admits. The default is what lets a container that says nothing about its
// caps run in a claimed namespace.
func Default(namespace, claimType string) (string, bool, error) {
	return lookup(namespace, claimType, "", "default")
}

func lookup(namespace, claimType, name, option string) (string, bool, error) {
	claims, err := List(namespace)
	if err != nil {
		return "", false, err
	}
	for _, c := range claims {
		if c.Type != claimType || c.Name != name {
			continue
		}
		value := c.Limit
		if option == "default" {
			value = c.Default
		}
		// A claim naming no limit says the namespace uses the resource,
		// not that it is capped on it.
		return value, value != "", nil
	}
	return "", false, nil
}

// Claim is a claim of a namespace, as its configuration writes it: the limit
// in the unit of the resource, and empty when the claim names none.
type Claim struct {
	Type    string
	Name    string
	Limit   string
	Default string
}

// List returns the claims of a namespace, in the order of its configuration,
// and none when this node does not hold it: see Limit.
func List(namespace string) ([]Claim, error) {
	configFile := naming.NamespaceConfigPath(namespace).ConfigFile()
	if !file.Exists(configFile) {
		return nil, nil
	}
	// The configuration file path is both the write target and the source to
	// read, so it is passed twice.
	cfg, err := xconfig.NewObject(configFile, configFile)
	if err != nil {
		return nil, err
	}
	var l []Claim
	for _, section := range cfg.SectionStrings() {
		if !strings.HasPrefix(section, "claim#") {
			continue
		}
		l = append(l, Claim{
			Type:    cfg.Get(key.New(section, "type")),
			Name:    cfg.Get(key.New(section, "name")),
			Limit:   cfg.Get(key.New(section, "limit")),
			Default: cfg.Get(key.New(section, "default")),
		})
	}
	return l, nil
}
