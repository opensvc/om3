package object

import (
	"context"
	"reflect"
	"testing"
)

func TestQueuedActionCmdArgs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action QueuedAction
		want   []string
	}{
		{"node", QueuedAction{Command: "pushasset"}, []string{"node", "pushasset"}},
		{"node selector", QueuedAction{Command: "freeze --node *"}, []string{"node", "freeze", "--node", "*"}},
		{"cluster", QueuedAction{Command: "cluster update pkg"}, []string{"cluster", "update", "pkg"}},
		{"service", QueuedAction{Svcname: "svc1", Command: "start"}, []string{"svc", "-s", "svc1", "start"}},
		{"service named cluster", QueuedAction{Svcname: "svc1", Command: "cluster"}, []string{"svc", "-s", "svc1", "cluster"}},
	} {
		got, err := tc.action.cmdArgs()
		if err != nil {
			t.Fatalf("%s: %s", tc.name, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// fakeDequeuer is a collector holding queued actions, recording what the
// node says of them.
type fakeDequeuer struct {
	actions []QueuedAction
	acked   []int
	done    []QueuedActionDone
}

func (f *fakeDequeuer) getActions(context.Context) ([]QueuedAction, error) {
	return f.actions, nil
}

func (f *fakeDequeuer) ackReceive(_ context.Context, ids []int) error {
	f.acked = append(f.acked, ids...)
	return nil
}

func (f *fakeDequeuer) sendDone(_ context.Context, result QueuedActionDone) error {
	f.done = append(f.done, result)
	return nil
}

// A node not running the actions of the collector takes them all the same,
// and says each refused, with the refusal for error, so the collector shows
// why and stops telling the node it has actions queued. None is run: the
// command of the action would fail the test if it were.
func TestDequeueRefused(t *testing.T) {
	f := &fakeDequeuer{actions: []QueuedAction{
		{Id: 1, Command: "freeze"},
		{Id: 2, Svcname: "svc1", Command: "stop"},
	}}
	const refusal = "refused: node n1 does not run the actions of the collector, collector.actions is not true"
	if err := dequeue(f, refusal); err != nil {
		t.Fatalf("dequeue: %s", err)
	}
	if !reflect.DeepEqual(f.acked, []int{1, 2}) {
		t.Errorf("acked %v, want [1 2]", f.acked)
	}
	if len(f.done) != 2 {
		t.Fatalf("done %d results, want 2", len(f.done))
	}
	for i, done := range f.done {
		if done.Id != i+1 || done.Ret != 1 || done.Stderr != refusal || done.Stdout != "" || done.DequeuedAt.IsZero() {
			t.Errorf("result %d: %+v", i, done)
		}
	}
}

// The actions of the collector are run only on a node saying so.
func TestCollectorActionsDefault(t *testing.T) {
	if kwCollectorActions.Default != "false" || kwCollectorActions.String() != "collector.actions" {
		t.Errorf("collector.actions: default %q, name %q", kwCollectorActions.Default, kwCollectorActions.String())
	}
}
