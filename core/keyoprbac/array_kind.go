package keyoprbac

import (
	"github.com/opensvc/om3/v3/core/naming"
)

// The keywords of an array or a pool object of a namespace are the ones of
// the types the namespace may have, see driver.Namespaced: a ceph array, its
// monitors held to the endpoint rules, its client and its keyring, and a
// rados pool resting on it, the ceph pool and namespace of its images. Their
// share and their nodes are the namespace's to write. Every other keyword is
// root's, as the options a pool hands to mkfs and mount: the node mounts the
// storage of a namespace nosuid and nodev, whatever the pool says.
//
// The objects of the system namespace are root's whole, see
// systemRegistryRbac in the daemon api.
func init() {
	def := rules["DEFAULT"]
	def.KindRules[naming.KindArray] = map[string]Rule{
		"type":      {},
		"share":     {},
		"nodes":     {},
		"mon_host":  {},
		"client_id": {},
		"keyring":   {},
	}
	def.KindDefaults[naming.KindArray] = &rootRule
	def.KindRules[naming.KindPool] = map[string]Rule{
		"type":          {},
		"share":         {},
		"nodes":         {},
		"array":         {},
		"rbd_pool":      {},
		"rbd_namespace": {},
	}
	def.KindDefaults[naming.KindPool] = &rootRule
	// A switch is an object of the system namespace alone, root's whole.
	def.KindDefaults[naming.KindSwitch] = &rootRule
	rules["DEFAULT"] = def
}
