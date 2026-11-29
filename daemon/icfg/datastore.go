package icfg

import (
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// dataStoreConfig returns what the listings of the objects holding keys show
// of the configuration, nil for an object of another kind: its keys counted
// and their size as stored, its share, and the server of a registry or the
// type and url of a store. The names and the values of the keys are not
// published.
func dataStoreConfig(kind naming.Kind, cf *xconfig.T) *instance.DataStoreConfig {
	switch kind {
	case naming.KindCfg, naming.KindSec, naming.KindUsr, naming.KindRegistry, naming.KindStore:
	default:
		return nil
	}
	ds := &instance.DataStoreConfig{}
	for _, option := range cf.Keys("data") {
		v, _ := cf.GetStrict(key.New("data", option))
		ds.Keys++
		ds.Size += int64(len(v))
	}
	if share, _ := cf.GetStrict(key.New("DEFAULT", "share")); share != "" {
		ds.Share = cf.GetStrings(key.New("DEFAULT", "share"))
	}
	switch kind {
	case naming.KindRegistry:
		ds.Server = cf.GetString(key.New("DEFAULT", "server"))
		ds.Username = cf.GetString(key.New("DEFAULT", "username"))
	case naming.KindStore:
		ds.Type = cf.GetString(key.New("DEFAULT", "type"))
		ds.URL = cf.GetString(key.New("DEFAULT", "url"))
	}
	return ds
}
