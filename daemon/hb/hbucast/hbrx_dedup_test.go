package hbucast

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/omcrypto"
	"github.com/opensvc/om3/v3/daemon/encryptconn"
	"github.com/opensvc/om3/v3/daemon/hb/hbctrl"
	"github.com/opensvc/om3/v3/daemon/hb/hbdedup"
	"github.com/opensvc/om3/v3/util/plog"
)

// twoLinks are two receivers of node1 sharing the frames delivered, as the
// heartbeats of a daemon do, each reading a connection from node2.
type twoLinks struct {
	cmdC  chan interface{}
	msgC  chan *hbtype.Msg
	conns [2]net.Conn
	peer  *omcrypto.T
}

func newTwoLinks(t testing.TB) *twoLinks {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	l := &twoLinks{
		cmdC: make(chan interface{}, 100),
		msgC: make(chan *hbtype.Msg, 1000),
		peer: omcrypto.New("node2", "c1", testKeyer(testSecret)),
	}
	dedup := hbdedup.NewCache(time.Minute)
	for i := range l.conns {
		r := &rx{
			ctx:     ctx,
			id:      fmt.Sprintf("hb#%d.rx", i),
			nodes:   map[string]string{"node2": "node2:10000"},
			timeout: time.Second,
			log:     plog.NewDefaultLogger(),
			cmdC:    l.cmdC,
			msgC:    l.msgC,
			dedup:   dedup,
		}
		server, client := net.Pipe()
		t.Cleanup(func() { _ = client.Close() })
		l.conns[i] = client
		go r.handleLoop(encryptconn.New(server, omcrypto.New("node1", "c1", testKeyer(testSecret))), "10.0.0.2")
	}
	return l
}

// frame returns the frame of a patch message of node2 like the ones of an
// idle cluster: 3 events, 4 KB.
func (l *twoLinks) frame(t testing.TB, gen uint64) []byte {
	t.Helper()
	data := json.RawMessage(`{"path":"ns1/svc/svc1","node":"node2","instance_status":{"avail":"up","overall":"up","resources":{"fs#1":{"status":"up","label":"` + strings.Repeat("x", 1100) + `"}}}}`)
	msg := hbtype.Msg{
		Kind:       "patch",
		DataCompat: agentinfo.DataCompat,
		Agent:      agentinfo.Local(),
		Gen:        node.Gen{"node1": 10, "node2": gen, "node3": 12},
		UpdatedAt:  time.Unix(1700000000, 0).Add(time.Duration(gen) * time.Second),
		Nodename:   "node2",
		RunID:      "run1",
		Events: map[string][]event.Event{
			fmt.Sprint(gen): {
				{Kind: "InstanceStatusUpdated", ID: 1, Data: data},
				{Kind: "InstanceStatusUpdated", ID: 2, Data: data},
				{Kind: "InstanceStatusUpdated", ID: 3, Data: data},
			},
		},
	}
	b, err := json.Marshal(msg)
	require.NoError(t, err)
	b, err = l.peer.Encrypt(b)
	require.NoError(t, err)
	return append(b, 0)
}

// send writes the same frame to the two links at the same time, as a peer
// sending a message over its two heartbeats, and waits for the two links to
// report the peer alive.
func (l *twoLinks) send(t testing.TB, frame []byte) {
	var wg sync.WaitGroup
	for _, conn := range l.conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := conn.Write(frame); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for range l.conns {
		select {
		case c := <-l.cmdC:
			if c.(hbctrl.CmdSetPeerSuccess).Nodename != "node2" {
				t.Errorf("unexpected %+v", c)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a link did not report the peer alive")
		}
	}
}

// The frame a peer sends over two heartbeats reaches the two receivers at
// the same time: one decodes and delivers it, the other waits for it and
// reports the peer alive. Both used to decode it, each finding it not
// delivered yet, and the daemon dropped the second message.
func TestAFrameReceivedByTwoLinksTogetherIsDecodedOnce(t *testing.T) {
	l := newTwoLinks(t)
	const frames = 200
	for gen := uint64(1); gen <= frames; gen++ {
		l.send(t, l.frame(t, gen))
	}
	// the link delivering reports the peer alive before it delivers
	delivered := make(map[uint64]int)
	deadline := time.After(5 * time.Second)
	for len(delivered) < frames {
		select {
		case msg := <-l.msgC:
			delivered[msg.Gen["node2"]]++
		case <-deadline:
			require.FailNowf(t, "timeout", "%d messages of %d delivered", len(delivered), frames)
		}
	}
	time.Sleep(50 * time.Millisecond)
	for len(l.msgC) > 0 {
		msg := <-l.msgC
		delivered[msg.Gen["node2"]]++
	}
	twice := 0
	for _, n := range delivered {
		if n > 1 {
			twice++
		}
	}
	assert.Zero(t, twice, "messages decoded and delivered by the two links, of %d", frames)
}

// BenchmarkAFrameOverTwoLinks is the cost for a node of a message a peer
// sends over two heartbeats.
func BenchmarkAFrameOverTwoLinks(b *testing.B) {
	l := newTwoLinks(b)
	frames := make([][]byte, 64)
	for i := range frames {
		frames[i] = l.frame(b, uint64(i+1))
	}
	delivered := 0
	cpu := func() time.Duration {
		var ru syscall.Rusage
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
		return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	}
	b.ReportAllocs()
	b.ResetTimer()
	cpu0 := cpu()
	for i := 0; i < b.N; i++ {
		if i%len(frames) == 0 && i > 0 {
			// new frames: the ones sent are remembered as delivered
			b.StopTimer()
			for j := range frames {
				frames[j] = l.frame(b, uint64(i+j+1))
			}
			b.StartTimer()
		}
		l.send(b, frames[i%len(frames)])
		for len(l.msgC) > 0 {
			<-l.msgC
			delivered++
		}
	}
	b.StopTimer()
	// the process cpu time, the encryption of the new frames included
	b.ReportMetric(float64(cpu()-cpu0)/float64(b.N), "cpu-ns/op")
	time.Sleep(10 * time.Millisecond)
	for len(l.msgC) > 0 {
		<-l.msgC
		delivered++
	}
	b.ReportMetric(float64(delivered)/float64(b.N), "decodes/op")
}
