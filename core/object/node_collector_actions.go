package object

import (
	"fmt"

	"github.com/opensvc/om3/v3/core/xconfig"
	"github.com/opensvc/om3/v3/util/key"
)

// KeepCollectorActions says whether the cluster configuration is to set
// collector.actions = true on a node an earlier agent ran on, v2 or v3.0.0,
// which ran the actions the collector queued without a keyword to turn
// them off: when the cluster or the node configuration names a collector,
// and none sets collector.actions, which would be the decision of its
// admin. The reason says why, either way.
func KeepCollectorActions(cluster, node *xconfig.T) (bool, string) {
	actions := kwCollectorActions.String()
	for _, cfg := range []*xconfig.T{cluster, node} {
		if k, ok := collectorActionsSetBy(cfg); ok {
			return false, fmt.Sprintf("%s is set", k)
		}
	}
	for _, cfg := range []*xconfig.T{cluster, node} {
		if k, ok := collectorNamedBy(cfg); ok {
			return true, fmt.Sprintf("%s names a collector, and %s is not set", k, actions)
		}
	}
	return false, "no collector is configured"
}

// collectorActionsSetBy returns the key setting collector.actions in the
// configuration, for every node or for one.
func collectorActionsSetBy(cfg *xconfig.T) (key.T, bool) {
	if cfg == nil {
		return key.T{}, false
	}
	for _, option := range cfg.Keys(kwCollectorActions.Section) {
		if base, _ := cutScope(option); base == kwCollectorActions.Option {
			return key.New(kwCollectorActions.Section, option), true
		}
	}
	return key.T{}, false
}

// collectorNamedBy returns the key naming the collector om feeds, for every
// node or for one: a collector one, or a deprecated node.collector* one.
// The v2 node.dbopensvc names none: om ignores it, and the migration drops
// it.
func collectorNamedBy(cfg *xconfig.T) (key.T, bool) {
	if cfg == nil {
		return key.T{}, false
	}
	for _, kw := range []*keywordRef{
		{kwCollectorURL.Section, kwCollectorURL.Option},
		{kwCollectorFeeder.Section, kwCollectorFeeder.Option},
		{kwCollectorServer.Section, kwCollectorServer.Option},
		{kwNodeCollector.Section, kwNodeCollector.Option},
		{kwNodeCollectorFeeder.Section, kwNodeCollectorFeeder.Option},
		{kwNodeCollectorServer.Section, kwNodeCollectorServer.Option},
	} {
		for _, option := range cfg.Keys(kw.section) {
			if base, _ := cutScope(option); base == kw.option {
				return key.New(kw.section, option), true
			}
		}
	}
	return key.T{}, false
}

// keywordRef names a keyword by its section and option.
type keywordRef struct {
	section, option string
}
