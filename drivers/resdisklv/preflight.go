package resdisklv

import (
	"context"
	"fmt"

	"github.com/opensvc/om3/v3/core/resource"
)

// ProvisionConflicts says the logical volume exists already, which the
// provision would adopt.
func (t *T) ProvisionConflicts(ctx context.Context) []string {
	if resource.PeerRecorded(ctx) {
		// The leader made it on the shared storage.
		return nil
	}
	if exists, err := t.lv().Exists(ctx); err == nil && exists {
		return []string{fmt.Sprintf("logical volume %s/%s exists", t.VGName, t.LVName)}
	}
	return nil
}
