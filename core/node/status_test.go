package node

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/status"
)

func Test_TStatus_DeepCopy(t *testing.T) {
	t1 := time.Now()
	value := &Status{
		Arbitrators: map[string]ArbitratorStatus{
			"node1": {
				URL:    "foo",
				Status: status.Up,
			},
		},
		FrozenAt: t1,
		Gen: Gen{
			"node1": uint64(19),
			"node2": uint64(10),
		},
		IsOverloaded: false,
		IsLeader:     true,
	}

	copyValue := value.DeepCopy()
	copyValue.Arbitrators["node1"] = ArbitratorStatus{
		URL:    "foo",
		Status: status.Warn,
	}
	copyValue.Arbitrators["node2"] = ArbitratorStatus{
		URL:    "bar",
		Status: status.Warn,
	}

	require.Equal(t, value.Arbitrators["node1"].URL, "foo")
	require.Equal(t, value.Arbitrators["node1"].Status, status.Up)
	_, hasNode2 := value.Arbitrators["node2"]
	require.False(t, hasNode2)
	require.Equal(t, copyValue.Arbitrators["node2"].URL, "bar")

	newFrozen := time.Now()
	value.FrozenAt = newFrozen
	require.True(t, value.FrozenAt.After(copyValue.FrozenAt))

	require.True(t, copyValue.FrozenAt.Equal(t1))
	copyValue.FrozenAt = time.Now()
	require.True(t, copyValue.FrozenAt.After(value.FrozenAt))
}
