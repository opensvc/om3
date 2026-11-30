package storeplakar

import (
	"context"
	"os/exec"

	"github.com/opensvc/om3/v3/util/capabilities"
)

func init() {
	capabilities.Register(capabilitiesScanner)
}

// capabilitiesScanner publishes the driver capability when a plakar binary is
// in the PATH. Without it, the store is not usable on this node.
func capabilitiesScanner(ctx context.Context) ([]string, error) {
	if _, err := exec.LookPath("plakar"); err != nil {
		return []string{}, nil
	}
	return []string{drvID.Cap()}, nil
}
