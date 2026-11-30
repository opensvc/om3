package om

import (
	"testing"

	"github.com/spf13/cobra"
)

// Every command merges the flags it inherits with its own: a persistent flag
// whose shorthand a command uses for another flag panics there, as the -n of
// the namespace of a kind command and the -n of the lines of its logs would.
func TestEveryCommandMergesItsFlags(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("%s: %v", c.CommandPath(), r)
			}
		}()
		_ = c.InheritedFlags()
		_ = c.Flags()
		for _, child := range c.Commands() {
			walk(child)
		}
	}
	walk(root)
}
