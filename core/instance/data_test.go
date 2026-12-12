package instance

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/status"
)

func Test_Mapper(t *testing.T) {
	mapper := NewData[Status]()
	p, _ := naming.ParsePath("foo")
	p2, _ := naming.ParsePath("bar")
	mapper.Set(p, "node1", &Status{Avail: status.Up})
	mapper.Set(p, "node2", &Status{Avail: status.Warn})
	mapper.Set(p2, "node2", &Status{Avail: status.Down})

	require.Equal(t, status.Up, mapper.GetByPathAndNode(p, "node1").Avail)
	require.Equal(t, status.Warn, mapper.GetByPathAndNode(p, "node2").Avail)
	require.Equal(t, status.Down, mapper.GetByPathAndNode(p2, "node2").Avail)
	require.Nil(t, mapper.GetByPathAndNode(p, "node3"))
	require.Len(t, mapper.GetAll(), 3)
	require.Len(t, mapper.GetByPath(p), 2)
	require.Len(t, mapper.GetByNode("node1"), 1)
	require.Len(t, mapper.GetByNode("node2"), 2)
	require.ElementsMatch(t, []naming.Path{p, p2}, mapper.GetPathsByNode("node2"))
	require.Empty(t, mapper.GetPathsByNode("node3"))
	require.ElementsMatch(t, []string{"node1", "node2"}, mapper.GetNodesByPath(p))
	require.Empty(t, mapper.GetNodesByPath(naming.Path{Name: "none", Kind: naming.KindSvc}))

	mapper.Unset(p, "node3")
	mapper.Unset(p, "node2")

	require.Equal(t, status.Up, mapper.GetByPathAndNode(p, "node1").Avail)
	require.Nil(t, mapper.GetByPathAndNode(p, "node2"))
	require.Nil(t, mapper.GetByPathAndNode(p, "node3"))
	require.Len(t, mapper.GetAll(), 2)
	require.Len(t, mapper.GetByPath(p), 1)
	require.Len(t, mapper.GetByNode("node1"), 1)
	require.Len(t, mapper.GetByNode("node2"), 1)
}

// Range hands every instance its value as held, and stops when asked.
func TestRangeHandsEveryInstanceItsValueAndStopsWhenAsked(t *testing.T) {
	mapper := NewData[Status]()
	p, _ := naming.ParsePath("foo")
	p2, _ := naming.ParsePath("bar")
	up := &Status{Avail: status.Up}
	mapper.Set(p, "node1", up)
	mapper.Set(p, "node2", &Status{Avail: status.Warn})
	mapper.Set(p2, "node2", &Status{Avail: status.Down})

	seen := make(map[string]*Status)
	mapper.Range(func(p naming.Path, nodename string, v *Status) bool {
		seen[InstanceString(p, nodename)] = v
		return true
	})
	require.Len(t, seen, 3)
	require.Same(t, up, seen[InstanceString(p, "node1")], "the value held, not a copy")
	require.Equal(t, status.Down, seen[InstanceString(p2, "node2")].Avail)

	n := 0
	mapper.Range(func(naming.Path, string, *Status) bool {
		n++
		return false
	})
	require.Equal(t, 1, n)
}
