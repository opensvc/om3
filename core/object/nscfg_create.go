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
func CreateNamespaceConfig(namespace string) (bool, error) {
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
	cfg := oc.Config()
	cfg.SetBase(base)
	if err := cfg.RecommitInvalid(); errors.Is(err, xconfig.ErrConfigChanged) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("%s: %w", p, err)
	}
	return true, nil
}
