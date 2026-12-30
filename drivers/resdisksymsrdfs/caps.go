package resdisksymsrdfs

import (
	"context"
	"os/exec"

	"github.com/opensvc/om3/v3/util/capabilities"
)

func init() {
	capabilities.Register(capabilitiesScanner)
}

func capabilitiesScanner(ctx context.Context) ([]string, error) {
	l := make([]string, 0)
	if _, err := exec.LookPath(symdg); err == nil {
		l = append(l, drvID.Cap(), altDrvID.Cap())
	}
	return l, nil
}
