package omcmd

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/object"
)

// A push failing is said in its row, and in the error the command returns,
// which counts the arrays not pushed, for the exit code: a skipped array is
// no failure.
func TestTheArrayPushesFailedAreCounted(t *testing.T) {
	l := []object.ArrayPush{
		{Name: "a1", Type: "pure", Result: object.ArrayPushPushed, Sections: 12},
		{Name: "a2", Type: "freenas", Result: object.ArrayPushSkipped, Message: "the freenas driver reports nothing to the collector"},
		{Name: "a3", Type: "pure", Result: object.ArrayPushFailed, Message: "401 Unauthorized"},
	}
	err := renderArrayPushes(l, nil, OptsGlobal{})
	assert.EqualError(t, err, "1 of 3 arrays not pushed")
	assert.NoError(t, renderArrayPushes(l[:2], nil, OptsGlobal{}))
}
