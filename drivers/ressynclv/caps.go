//go:build linux

package ressynclv

import (
	"context"

	"github.com/opensvc/om3/v3/util/capabilities"
	"github.com/opensvc/om3/v3/util/lvm2"
)

func init() {
	capabilities.Register(capabilitiesScanner)
}

func capabilitiesScanner(ctx context.Context) ([]string, error) {
	if !lvm2.IsCapable() || !lvm2.HasThinTools() {
		return []string{}, nil
	}
	return []string{drvID.Cap()}, nil
}
