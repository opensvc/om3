package hbmcast

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/daemon/hb/hbaudit"
	"github.com/opensvc/om3/v3/daemon/hb/hbcrypto"
	"github.com/opensvc/om3/v3/daemon/hb/hbctrl"
	"github.com/opensvc/om3/v3/daemon/hb/hbdedup"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/plog"
)

type (
	// rx holds an hb unicast receiver
	rx struct {
		sync.WaitGroup

		// decodeErrors logs the peers whose messages decrypt and do not
		// decode.
		decodeErrors hbctrl.DecodeErrors
		ctx          context.Context
		id           string
		nodes        []string
		udpAddr      *net.UDPAddr
		intf         *net.Interface
		timeout      time.Duration
		assembly     map[string]msgMap

		name   string
		log    *plog.Logger
		cmdC   chan<- interface{}
		msgC   chan<- *hbtype.Msg
		cancel func()

		// crypto decrypts with the crypto current at call time: the
		// receiver outlives heartbeat secret rotations.
		crypto hbcrypto.Loader

		// dedup holds the frames the other hb links already delivered
		dedup *hbdedup.Cache

		// sent holds this node's own recent message ids, so its own
		// multicast can be dropped on the fragment header
		sent *selfIDs

		// sweptAt is when the messages never completed were last dropped
		// from the assembly, see sweep.
		sweptAt time.Time

		// now is time.Now, replaced by the tests.
		now func() time.Time

		// warns limits the warnings about the datagrams received, see
		// warnf.
		warns *rate.Limiter

		// warnsDropped counts the warnings dropped since the last one
		// logged.
		warnsDropped int
	}
	assembly map[string]msgMap
	msgMap   map[string]*pendingMsg
	dataMap  map[int][]byte

	// pendingMsg is a message being assembled: its fragments received,
	// and when the last of them was, on the local monotonic clock.
	pendingMsg struct {
		chunks dataMap
		fedAt  time.Time
	}
)

// ID implements the ID function of the Receiver interface for rx
func (t *rx) ID() string {
	return t.id
}

// Stop implements the Stop function of the Receiver interface for rx
func (t *rx) Stop() error {
	t.log.Tracef("cancelling")
	t.cancel()
	for _, node := range t.nodes {
		t.cmdC <- hbctrl.CmdDelWatcher{
			HbID:     t.id,
			Nodename: node,
		}
	}
	t.Wait()
	t.log.Tracef("wait done")
	return nil
}

func (t *rx) streamPeerDesc() string {
	if t.intf != nil {
		return fmt.Sprintf("%s@%s ← *", t.udpAddr, t.intf.Name)
	} else {
		return fmt.Sprintf("%s ← *", t.udpAddr)
	}
}

// Start implements the Start function of the Receiver interface for rx
// TODO need purge too old or dropped node assembly ?
func (t *rx) Start(cmdC chan<- interface{}, msgC chan<- *hbtype.Msg) error {
	ctx, cancel := context.WithCancel(t.ctx)
	t.cmdC = cmdC
	t.msgC = msgC
	t.ctx = ctx
	t.cancel = cancel

	auditName := strings.Replace(t.id, "hb#", "hb:", 1)
	hbaudit.EnableAudit(ctx, t.id, t.log, "hb", auditName, strings.TrimSuffix(auditName, ".rx"))

	t.log.Infof("starting")
	t.assembly = make(assembly)
	started := make(chan bool)
	t.Add(1)
	go func() {
		defer t.Done()
		for _, node := range t.nodes {
			cmdC <- hbctrl.CmdAddWatcher{
				HbID:     t.id,
				Nodename: node,
				Ctx:      ctx,
				Timeout:  t.timeout,
				Desc:     t.streamPeerDesc(),
			}
		}
		listener, err := net.ListenMulticastUDP("udp", t.intf, t.udpAddr)
		if err != nil {
			t.log.Errorf("listen multicast udp %s: %s", t.udpAddr, err)
			return
		}
		listener.SetReadBuffer(MaxDatagramSize)
		t.log.Infof("listen on %s", t.udpAddr)
		defer listener.Close()

		t.Add(1)
		go func() {
			defer t.Done()
			select {
			case <-ctx.Done():
				t.log.Tracef("closing listener")
				_ = listener.Close()
				t.log.Tracef("closed listener")
				t.cancel()
				return
			}
		}()
		started <- true
		t.crypto = hbcrypto.LoaderFromContext(ctx)
		t.dedup = hbdedup.CacheFromContext(ctx)
		b := make([]byte, MaxDatagramSize)
		for {
			n, src, err := listener.ReadFromUDP(b)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					t.log.Tracef("closed connection: %s", err)
					break
				}
				t.log.Infof("read: %s", err)
				// avoid fast loop
				time.Sleep(200 * time.Millisecond)
				// nothing was read, and there is no source
				continue
			}
			t.recv(src, n, b)
		}
		t.log.Infof("stopped")
	}()
	<-started
	t.log.Infof("started")
	return nil
}

func (t *rx) recv(src *net.UDPAddr, n int, b []byte) {
	// The fragments are assembled by source address, not by address and
	// port: the sender uses a new socket, so a new port, for each message,
	// and an entry by port was kept for each message received, for the
	// life of the daemon.
	s := src.IP.String()
	b = b[:n]
	f, err := decodeFragment(b)
	if err != nil {
		t.warnf("decode fragment from src %s: %s", s, err)
		return
	}

	if f.MsgID == "" {
		t.log.Tracef("not a udp message frame")
		return
	}
	if t.sent.has(f.MsgID) {
		// Our own multicast, coming back to us. Dropped here rather than
		// after the message it belongs to has been reassembled and
		// decrypted, which is where the nodename that identifies it as
		// ours can first be read.
		t.log.Tracef("recv: drop own fragment")
		return
	}
	// A fragment that is refused is refused here, before it changes
	// anything of the assembly: one that starts a message makes room for
	// it by dropping another, and one that continues a message would
	// complete it short, or drop it. Total and Index are whatever the
	// datagram says, and the json framing carries any integer.
	if f.Total < 1 || f.Total > MaxFragments {
		t.warnf("fragment of %d from src %s msg %x, where 1 to %d are expected => drop the fragment", f.Total, s, f.MsgID, MaxFragments)
		return
	}
	if f.Index < 1 || f.Index > f.Total {
		t.warnf("fragment %d of %d from src %s msg %x => drop the fragment", f.Index, f.Total, s, f.MsgID)
		return
	}
	now := t.clock()
	t.sweep(now)
	msgs, ok := t.assembly[s]
	if !ok {
		msgs = msgMap{}
		t.assembly[s] = msgs
	}
	pending, ok := msgs[f.MsgID]
	if !ok {
		// verify message DoS. The bound is checked when a fragment starts
		// a message, not when it continues one, and makes room by
		// dropping the message fed least recently: a message that lost a
		// fragment, or one a source spoofing this one floods, rather than
		// all the messages of the source, the one this fragment continues
		// included.
		if len(msgs) >= MaxMessages {
			oldest := ""
			for id, m := range msgs {
				if oldest == "" || m.fedAt.Before(msgs[oldest].fedAt) {
					oldest = id
				}
			}
			t.warnf("too many pending messages from src %s => drop msg %x, fed least recently", s, oldest)
			delete(msgs, oldest)
		}
		pending = &pendingMsg{chunks: dataMap{}}
		msgs[f.MsgID] = pending
	}

	// The fragments held for a message are bounded by the checks above:
	// an index is at most MaxFragments.
	chunks := pending.chunks
	chunks[f.Index] = f.Chunk
	pending.fedAt = now

	t.log.Tracef("recv: %d/%d", len(chunks), f.Total)
	if len(chunks) < f.Total {
		// more fragments to come
		return
	}

	// assemble chunks of f.MsgID from peer s
	defer t.dropPending(s, f.MsgID)
	var encMsg []byte
	if f.Total > 1 {
		var message []byte
		for i := 1; i <= f.Total; i++ {
			chunk, ok := chunks[i]
			if !ok {
				t.warnf("missing fragment %d in msg %x from src %s => purge", i, f.MsgID, s)
				return
			}
			message = append(message, chunk...)
		}
		encMsg = message
	} else {
		encMsg = chunks[1]
	}
	key := hbdedup.NewKey(encMsg)
	nodename, seen, claim := t.dedup.Begin(t.ctx, key)
	defer claim.End()
	if seen {
		// another hb link delivered this very frame: the peer is alive on
		// this one too, but the message is already in the daemon
		t.log.Tracef("recv: msg from %s already delivered by another hb", s)
		select {
		case <-t.ctx.Done():
			return
		case t.cmdC <- hbctrl.CmdSetPeerSuccess{
			Nodename: nodename,
			HbID:     t.id,
			Success:  true,
		}:
		}
		return
	}

	b, nodename, err = t.crypto.DecryptWithNode(encMsg)
	if err != nil {
		t.log.Tracef("recv: decrypting msg from %s: %s: %s", s, hex.Dump(encMsg), err)
		return
	}
	if nodename == hostname.Hostname() {
		// Our own multicast, coming back to us. The fragment header check
		// above catches these first now; this stays as the backstop for
		// what it cannot see, a datagram from a tx that has since
		// restarted, or one whose id has aged out of the ring. Not
		// recorded as delivered: it never reaches the daemon, and a peer
		// frame can't collide with it on the nodename the dedup would
		// then serve.
		t.log.Tracef("recv: drop msg from self")
		return
	}
	if !slices.Contains(t.nodes, nodename) {
		t.log.Tracef("recv: msg from %s encrypted by %s, which is not a peer of this heartbeat", s, nodename)
		return
	}
	// The message decrypted, so the node that encrypted it is alive,
	// whether or not this agent can read what it says.
	select {
	case <-t.ctx.Done():
		return
	case t.cmdC <- hbctrl.CmdSetPeerSuccess{
		Nodename: nodename,
		HbID:     t.id,
		Success:  true,
	}:
	}
	data, err := hbtype.Decode(b)
	if err != nil {
		t.decodeErrors.Failed(t.log, nodename, err)
		return
	}
	t.decodeErrors.Succeeded(t.log, nodename)
	// The daemon stops reading the messages before it stops the
	// receivers: a send it no longer reads would hold this one for good.
	select {
	case <-t.ctx.Done():
		return
	case t.msgC <- &data:
	}
	t.dedup.Delivered(key, data.Nodename)
}

func newRx(ctx context.Context, name string, nodes []string, udpAddr *net.UDPAddr, intf *net.Interface, timeout time.Duration, sent *selfIDs) *rx {
	id := name + ".rx"
	return &rx{
		sent:    sent,
		ctx:     ctx,
		id:      id,
		nodes:   nodes,
		udpAddr: udpAddr,
		intf:    intf,
		timeout: timeout,
		log: plog.NewDefaultLogger().Attr("pkg", "daemon/hb/hbmcast").
			Attr("hb_func", "rx").
			Attr("hb_name", name).
			Attr("hb_id", id).
			WithPrefix("daemon: hb: mcast: rx: " + name + ": "),
	}
}

// dropPending forgets the message id of the source s, and the source once
// it has no message being assembled.
func (t *rx) dropPending(s, id string) {
	msgs, ok := t.assembly[s]
	if !ok {
		return
	}
	delete(msgs, id)
	if len(msgs) == 0 {
		delete(t.assembly, s)
	}
}

// pendingTimeout is how long a message being assembled waits for its next
// fragment. The fragments of a message are sent together: one that waited
// the heartbeat timeout lost a fragment, and a newer message replaced it.
func (t *rx) pendingTimeout() time.Duration {
	if t.timeout > 0 {
		return t.timeout
	}
	return 15 * time.Second
}

// sweep drops the messages that waited for their next fragment longer than
// pendingTimeout, at most once a pendingTimeout: a source sending
// fragments of messages it never completes, a peer that lost a fragment or
// a host spoofing it, holds them no longer.
func (t *rx) sweep(now time.Time) {
	timeout := t.pendingTimeout()
	if now.Sub(t.sweptAt) < timeout {
		return
	}
	t.sweptAt = now
	for s, msgs := range t.assembly {
		for id, m := range msgs {
			if now.Sub(m.fedAt) >= timeout {
				t.log.Tracef("drop msg %s from src %s, incomplete for %s", id, s, now.Sub(m.fedAt))
				delete(msgs, id)
			}
		}
		if len(msgs) == 0 {
			delete(t.assembly, s)
		}
	}
}

// clock returns the current time, on the local monotonic clock.
func (t *rx) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

const (
	// warnBurst is the number of warnings about the datagrams received
	// logged in a row, warnEvery the time it takes to log one more past
	// them: datagrams are what any host on the segment sends, and a
	// flood of malformed ones must not be a flood of log lines.
	warnBurst = 5
	warnEvery = 10 * time.Second
)

// warnf logs a warning about a datagram received, within warnBurst in a
// row and one per warnEvery past them. A warning logged after some were
// dropped says how many.
func (t *rx) warnf(format string, args ...any) {
	if t.warns == nil {
		t.warns = rate.NewLimiter(rate.Every(warnEvery), warnBurst)
	}
	if !t.warns.AllowN(t.clock(), 1) {
		t.warnsDropped++
		return
	}
	if t.warnsDropped > 0 {
		format += " (%d similar warnings dropped)"
		args = append(args, t.warnsDropped)
		t.warnsDropped = 0
	}
	t.log.Warnf(format, args...)
}
