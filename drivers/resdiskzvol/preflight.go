package resdiskzvol

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/resource"
)

// ProvisionConflicts says the volume exists already, which the provision
// would adopt.
func (t *T) ProvisionConflicts(ctx context.Context) []string {
	if resource.PeerRecorded(ctx) {
		// The leader made it on the shared storage.
		return nil
	}
	if exists, err := t.hasIt(); err == nil && exists {
		return []string{fmt.Sprintf("zvol %s exists", t.Name)}
	}
	return nil
}
