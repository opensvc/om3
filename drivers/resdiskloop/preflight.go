package resdiskloop

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/resource"
	"github.com/opensvc/om3/v3/util/file"
)

// ProvisionConflicts says the file the loop device is backed by exists
// already, which the provision would adopt.
func (t *T) ProvisionConflicts(ctx context.Context) []string {
	if resource.PeerRecorded(ctx) {
		// The leader made it on the shared storage.
		return nil
	}
	if t.File != "" && file.Exists(t.File) {
		return []string{fmt.Sprintf("file %s exists", t.File)}
	}
	return nil
}
