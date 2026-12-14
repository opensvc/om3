package plog

import (
	"bytes"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countStringer counts its String calls, which are the formats of the
// messages it is an argument of.
type countStringer struct{ n int }

func (t *countStringer) String() string {
	t.n++
	return "x"
}

// A message the logger level drops is not formatted, unless an audit queue
// takes it: the audit queue takes the messages of every level.
func TestAMessageDroppedByTheLevelIsNotFormatted(t *testing.T) {
	var out bytes.Buffer
	l := NewLogger(zerolog.New(&out).Level(zerolog.InfoLevel))
	arg := &countStringer{}

	l.Tracef("trace %s", arg)
	l.Debugf("debug %s", arg)
	assert.Equal(t, 0, arg.n, "no format of the messages dropped")
	assert.Empty(t, out.String())

	l.Infof("info %s", arg)
	assert.Equal(t, 1, arg.n)
	assert.Contains(t, out.String(), "info x")

	q := make(chan LogMessage, 1)
	require.NoError(t, l.SetAuditQ(q))
	l.Tracef("trace %s", arg)
	assert.Equal(t, 2, arg.n, "the audit queue takes the trace message")
	m := <-q
	assert.Equal(t, zerolog.TraceLevel, m.Level)
	assert.Equal(t, "trace x", m.Message)
	assert.NotContains(t, out.String(), "trace x", "the logger still drops it")
}
