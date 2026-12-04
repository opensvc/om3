package icfg

import (
	"github.com/opensvc/om3/v3/core/instance"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// dataStoreConfig returns what the objects holding keys have in common, as
// their listings show it, nil for an object of another kind: its keys
// counted and their size as stored, and its share. The names and the values
// of the keys are not published.
func dataStoreConfig(kind naming.Kind, cf *xconfig.T) *instance.DataStoreConfig {
	switch kind {
	case naming.KindCfg, naming.KindSec, naming.KindUsr, naming.KindRegistry, naming.KindStore, naming.KindArray, naming.KindSwitch:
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
	return ds
}

// registryConfig returns what a registry is, nil for another kind: its
// server and its username.
func registryConfig(kind naming.Kind, cf *xconfig.T) *instance.RegistryConfig {
	if kind != naming.KindRegistry {
		return nil
	}
	return &instance.RegistryConfig{
		Server:   cf.GetString(key.New("DEFAULT", "server")),
		Username: cf.GetString(key.New("DEFAULT", "username")),
	}
}

// storeConfig returns what a store is, nil for another kind: its type and
// its url.
func storeConfig(kind naming.Kind, cf *xconfig.T) *instance.StoreConfig {
	if kind != naming.KindStore {
		return nil
	}
	return &instance.StoreConfig{
		Type: cf.GetString(key.New("DEFAULT", "type")),
		URL:  cf.GetString(key.New("DEFAULT", "url")),
	}
}
