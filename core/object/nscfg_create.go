package object

import (
	"errors"
	"fmt"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/xconfig"
)

// CreateNamespaceConfig writes the configuration of a namespace that has
// none, empty but for its id, and says whether it did: a configuration
// already there, or written by someone else meanwhile, is left as it is.
//
// An empty configuration limits nothing. It is the object the limits, the
// caps and the policies of the namespace are set on.
//
// refuse, if any, is run as the write lands, under the lock of the file the
// delete takes to remove it: its error refuses the write, and is returned.
func CreateNamespaceConfig(namespace string, refuse func(p naming.Path) error) (bool, error) {
	p := naming.NamespaceConfigPath(namespace)
	base, err := xconfig.ReadBase(p.ConfigFile())
	if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	if base.Exists() {
		return false, nil
	}
	_, b, err := CreatedConfig(p, nil, false)
	if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	oc, err := NewConfigurer(p, WithConfigData(b))
	if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	var refusal error
	if refuse != nil {
		base = base.Landing(func() (func(bool), error) {
			refusal = refuse(p)
			return nil, refusal
		})
	}
	cfg := oc.Config()
	cfg.SetBase(base)
	if err := cfg.RecommitInvalid(); refusal != nil {
		// Before the test of the changed file, which a refusal may be too.
		return false, refusal
	} else if errors.Is(err, xconfig.ErrConfigChanged) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	return true, nil
}
