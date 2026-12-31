package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The selector asked for wins over the one the command shows by default, "*"
// of "om mon" and "**" of "om cluster status", which hid it.
func TestObjectMonitorSelector(t *testing.T) {
	for _, c := range []struct {
		option, defaultSelector, kind, expected string
	}{
		{"", "*", "", "*"},
		{"", "**", "", "**"},
		{"test/svc/web", "*", "", "test/svc/web"},
		{"test/svc/w*", "**", "", "test/svc/w*"},
		{"", "", "svc", "*/svc/*"},
		{"test/svc/web", "", "svc", "test/svc/web"},
	} {
		cmd := CmdObjectMonitor{ObjectSelector: c.option}
		assert.Equal(t, c.expected, cmd.mergedSelector(c.defaultSelector, c.kind), "%+v", c)
	}
}
