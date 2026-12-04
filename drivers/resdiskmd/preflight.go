package resdiskmd

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/resource"
)

// ProvisionConflicts says the array exists already, which the provision
// would adopt.
func (t *T) ProvisionConflicts(ctx context.Context) []string {
	if resource.PeerRecorded(ctx) {
		// The leader made it on the shared storage.
		return nil
	}
	if exists, err := t.existsFresh(ctx); err == nil && exists {
		return []string{fmt.Sprintf("md %s exists", t.Label(ctx))}
	}
	return nil
}
