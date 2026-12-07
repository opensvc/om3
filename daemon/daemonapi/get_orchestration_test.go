package daemonapi

import (
	"strings"
	"testing"

	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/session"
)

// The spec names every state an orchestration is listed in: failed was
// missing, a client generated from it taking the state for unknown.
func TestTheSpecNamesEveryOrchestrationState(t *testing.T) {
	spec, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	description := spec.Components.Schemas["OrchestrationItem"].Value.Properties["state"].Value.Description
	for _, state := range []session.State{
		session.StateRunning,
		session.StateSucceeded,
		session.StateFailed,
		session.StateAborted,
		session.StateRefused,
	} {
		if !strings.Contains(description, string(state)) {
			t.Errorf("the description of the state of an OrchestrationItem does not name %s: %s", state, description)
		}
	}
}
