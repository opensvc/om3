package daemonapi

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/naming"
)

// The keys of a registry, a store, an array and a switch are read as the ones of a
// sec, by the secret readers of the namespace, so their reads are audited as
// the ones of a sec are.
func TestSecretKeyKindsAreTheOnesReadAsASec(t *testing.T) {
	for _, kind := range []naming.Kind{naming.KindSec, naming.KindRegistry, naming.KindStore, naming.KindArray, naming.KindSwitch} {
		assert.True(t, secretKeyKinds.Has(kind), kind.String())
	}
	for _, kind := range []naming.Kind{naming.KindCfg, naming.KindUsr, naming.KindSvc, naming.KindVol} {
		assert.False(t, secretKeyKinds.Has(kind), kind.String())
	}
}
