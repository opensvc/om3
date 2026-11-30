package keyoprbac

import (
	"maps"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/daemon/rbac"
)

// The keywords of a store object are the ones of a store section of a sec,
// in its DEFAULT section, judged by the same rules: a store of a namespace is
// one it reaches over the network, with the keys of the store alone. Its
// share and its nodes are the namespace's to write, and a keyword the rules
// do not name, as the shared of a tar store, a directory of each node, is
// root's.
func init() {
	def := rules["DEFAULT"]
	storeRules := maps.Clone(rules["store"].Rules)
	storeRules["share"] = Rule{}
	storeRules["nodes"] = Rule{}
	storeRules["shared"] = Rule{
		Grant:  rbac.GrantRoot,
		Reason: "a store shared by the nodes, as a directory of each of them, requires the root grant",
	}
	def.KindRules[naming.KindStore] = storeRules
	def.KindDefaults[naming.KindStore] = &rootRule
	rules["DEFAULT"] = def
}
