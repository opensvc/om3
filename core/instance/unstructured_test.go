package instance

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/core/status"
)

// jsonKeys returns the names the fields of the struct type t, its embedded
// structs included, are encoded with in json.
func jsonKeys(t reflect.Type, keys map[string]bool) map[string]bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			jsonKeys(f.Type, keys)
			continue
		}
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

// The unstructured form of the instance data, the one the commands print,
// names its keys as the json the nodes exchange does, a rename of a json
// key not left behind in it. The flex settings of a config are the only
// keys it flattens.
func TestUnstructuredNamesTheKeysAsJSON(t *testing.T) {
	flattened := map[string]bool{"max": true, "min": true, "target": true}
	check := func(name string, v any, unstructured map[string]any) {
		keys := jsonKeys(reflect.TypeOf(v), map[string]bool{})
		for k := range unstructured {
			if flattened[k] {
				continue
			}
			assert.True(t, keys[k], "%s: the unstructured key %s is not a json key", name, k)
		}
	}

	cfg := Config{
		ActorConfig: &ActorConfig{
			Resources: ResourceConfigs{"fs#1": ResourceConfig{}},
			Subsets:   SubsetConfigs{"subset#fs:g1": SubsetConfig{Parallel: true}},
			Flex:      &FlexConfig{},
		},
		VolConfig: &VolConfig{Charges: map[string]int64{"mem": 1}},
	}
	check("config", cfg, cfg.Unstructured())

	mon := Monitor{
		Resources: ResourceMonitors{"fs#1": ResourceMonitor{}},
		Parents:   map[string]status.T{"ns1/svc/p": status.Up},
		Children:  map[string]status.T{"ns1/svc/c": status.Up},
	}
	check("monitor", mon, mon.Unstructured())

	st := Status{Resources: ResourceStatuses{"fs#1": resource.Status{}}}
	check("status", st, st.Unstructured())
}
