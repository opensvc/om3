package commoncmd

import "github.com/opensvc/om3/v3/core/naming"

// ObjectListOutput returns the columns the object list of a kind renders: the
// availability of the objects running resources, with the topology, the
// pool, the size and what a volume holds, and what the configuration says of
// the objects holding keys, which have none to run: their keys counted and
// their size, their share, and the server of a registry. A namespace has what
// its objects hold of the cluster, and its limits.
func ObjectListOutput(kind string) string {
	switch naming.Kind(kind) {
	case naming.KindUsr:
		// A usr of the system namespace is named by its name alone, as
		// the secrets keyword names it usr/<name>.
		return "tab=USR:meta.object|ref,OBJECT:meta.object,KEYS:data.datastore.keys,SIZE:data.datastore.size|size,SHARE:data.datastore.share[*]"
	case naming.KindCfg, naming.KindSec:
		return "tab=OBJECT:meta.object,KEYS:data.datastore.keys,SIZE:data.datastore.size|size,SHARE:data.datastore.share[*]"
	case naming.KindVol:
		return "tab=OBJECT:meta.object,AVAIL:data.avail|status,OVERALL:data.overall|status,TOPOLOGY:data.topology,POOL:data.pool|ref,SIZE:data.size|size,USED:data.used|size"
	case naming.KindRegistry:
		// A registry of the system namespace is named by its name alone.
		return "tab=REGISTRY:meta.object|ref,OBJECT:meta.object,SERVER:data.registry.server,USERNAME:data.registry.username,KEYS:data.datastore.keys,SHARE:data.datastore.share[*]"
	case naming.KindNscfg:
		// What the namespace holds, and what it may, and how many objects
		// run with no cap, which the cpu and the memory do not count: the
		// status of the namespace names them.
		return "tab=NAMESPACE:meta.object,OVERALL:data.namespace.overall|status,OBJECTS:data.namespace.objects," +
			"POOL_USED:data.namespace.pool.used|size,POOL_LIMIT:data.namespace.pool.limit|size," +
			"IP_USED:data.namespace.network.used,IP_LIMIT:data.namespace.network.limit," +
			"CPU:data.namespace.cpu.used,CPU_LIMIT:data.namespace.cpu.limit," +
			"MEM:data.namespace.memory.used|size,MEM_LIMIT:data.namespace.memory.limit|size," +
			"UNCAPPED:data.namespace.objects_uncapped"
	default:
		return "tab=OBJECT:meta.object,AVAIL:data.avail|status,OVERALL:data.overall|status"
	}
}
