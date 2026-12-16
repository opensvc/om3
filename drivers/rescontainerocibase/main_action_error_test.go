package rescontainerocibase

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The error of a main action keeps its cause: the run of a task reads a
// start that timed out from it, to stop the container the engine client
// left running.
func TestTheErrorOfAMainActionKeepsItsCause(t *testing.T) {
	err := (&BT{}).logMainAction("start", fmt.Errorf("the container did not start within start_timeout (10s): %w", context.DeadlineExceeded))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.EqualError(t, err, "start: the container did not start within start_timeout (10s): context deadline exceeded")
}
