package commoncmd

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/daemon/api"
)

func TestRenderNamespace(t *testing.T) {
	poolLimit, cpuLimit := int64(10<<30), 1.0
	s := renderNamespace("test/", api.NamespaceUsage{
		Issues:        []string{"cpu: 1 object has no cap, and escapes the limit of 1"},
		Objects:       3,
		ObjectsByKind: map[string]int{"vol": 1, "svc": 2},
		Pool:          api.NamespaceClaims{Items: []api.NamespaceClaimUsage{{Name: "p1", Used: 1 << 30, Limit: &poolLimit}}},
		Network:       api.NamespaceClaims{Items: []api.NamespaceClaimUsage{{Name: "n1", Used: 2}}},
		Cpu:           api.NamespaceCPUUsage{Used: 0.7, Limit: &cpuLimit, Uncapped: []string{"test/svc/b"}},
		Memory:        api.NamespaceMemoryUsage{Used: 1 << 20, Uncapped: []string{"test/svc/a", "test/svc/b"}},
	})
	assert.Equal(t, `test/
  Objects: 3
    svc:  2
    vol:  1

  Issues:
    cpu: 1 object has no cap, and escapes the limit of 1

  Usage:
    TYPE     NAME  USED  LIMIT  FREE
    pool     p1    1gi   10gi   9gi
    network  n1    2     -      -
    cpu      -     0.7   1      0.3
    memory   -     1mi   -      -

  Uncapped:
    OBJECT      CAPS MISSING
    test/svc/a  memory
    test/svc/b  cpu,memory
`, s)
}
