package resapp

import (
	"context"

	"github.com/opensvc/om3/v3/core/actioncontext"
)

// ProvisionStarts says whether the provision of an app starts it: on the
// placement leader, and on every node for a standby resource.
//
// Off the leader, the provision of an instance stops what it started, the
// leader starting the instance. An app started there for that while needs
// what it reads and writes, which the resources the leader alone starts
// hold, as a fs of a shared disk: the path is not there, the command exits
// at once, and the start fails the provision of the node. Starting it serves
// nothing either: an app has nothing to provision.
func ProvisionStarts(ctx context.Context, standby bool) bool {
	return standby || actioncontext.IsLeader(ctx)
}
