package commoncmd

import "github.com/opensvc/om3/v3/core/naming"

// ObjectListOutput returns the columns the object list of a kind renders: the
// availability of the objects running resources, and what the configuration
// says of the objects holding keys, which have none to run: their keys
// counted and their size, their share, and the server of a registry.
func ObjectListOutput(kind string) string {
	switch naming.Kind(kind) {
	case naming.KindCfg, naming.KindSec, naming.KindUsr:
		return "tab=OBJECT:meta.object,KEYS:data.datastore.keys,SIZE:data.datastore.size,SHARE:data.datastore.share[*]"
	case naming.KindRegistry:
		return "tab=OBJECT:meta.object,SERVER:data.datastore.server,USERNAME:data.datastore.username,KEYS:data.datastore.keys,SHARE:data.datastore.share[*]"
	default:
		return "tab=OBJECT:meta.object,AVAIL:data.avail,OVERALL:data.overall"
	}
}
