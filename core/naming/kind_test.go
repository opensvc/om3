package naming

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKind(t *testing.T) {
	tests := map[string]struct {
		kind   string
		output string
		ok     bool
	}{
		"valid kind": {
			kind:   "svc",
			output: "svc",
		},
		"invalid kind": {
			kind:   "invalid",
			output: "",
		},
	}
	for testName, test := range tests {
		t.Logf("%s", testName)
		k := ParseKind(test.kind)
		output := k.String()
		assert.Equal(t, test.output, output)
	}

}

// The key commands act on the objects holding keys: the datastores, and
// the registries, the stores, the arrays and the switches, whose keys are
// encrypted as the ones of a sec.
func TestTheKindsHoldingKeys(t *testing.T) {
	for _, kind := range []Kind{KindCfg, KindSec, KindUsr, KindRegistry, KindStore, KindArray, KindSwitch} {
		assert.True(t, kind.HoldsKeys(), kind)
	}
	for _, kind := range []Kind{KindSvc, KindVol, KindNetwork, KindPool, KindNscfg} {
		assert.False(t, kind.HoldsKeys(), kind)
	}
}
