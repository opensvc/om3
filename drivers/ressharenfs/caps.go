package ressharenfs

import (
	"context"
	"os/exec"

	"github.com/opensvc/om3/v3/util/capabilities"
)

func init() {
	capabilities.Register(capabilitiesScanner)
}

func capabilitiesScanner(ctx context.Context) ([]string, error) {
	if _, err := exec.LookPath("exportfs"); err != nil {
		return []string{}, nil
	}
	if _, err := exec.LookPath("showmount"); err != nil {
		return []string{}, nil
	}
	return []string{drvID.Cap()}, nil
}

// getPath returns the path of the binary, looked up at each call, the base
// name when the PATH has none, for the command to say so. Replaced by the
// tests.
var getPath = func(base string) string {
	if p, err := exec.LookPath(base); err == nil {
		return p
	}
	return base
}
