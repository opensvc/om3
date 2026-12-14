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
	}
	assembly map[string]msgMap
	msgMap   map[string]dataMap
	dataMap  map[int][]byte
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
		t.log.Warnf("decode fragment from src %s: %s", s, err)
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
	// verify message DoS
	if msgs, ok := t.assembly[s]; !ok {
		t.assembly[s] = msgMap{}
	} else if len(msgs) > MaxMessages {
		t.log.Warnf("too many pending messages from src %s => purge", s)
		t.assembly[s] = msgMap{}
	}
	msg := t.assembly[s]

	// verify fragment DoS
	if f.Total > MaxFragments {
		// fast drop (len(fragments) will exceed MaxFragments)
		t.log.Warnf("too many  fragments from src %s msg %s => drop", s, f.MsgID)
		return
	} else if fragments, ok := msg[f.MsgID]; !ok {
		msg[f.MsgID] = dataMap{}
		t.assembly[s] = msg
	} else if len(fragments) > MaxFragments {
		t.log.Warnf("too many pending message fragments from src %s msg %s => purge", s, f.MsgID)
		// TODO delete(msg, f.MsgID) ?
		msg[f.MsgID] = dataMap{}
		t.assembly[s] = msg
		return
	}

	chunks := msg[f.MsgID]
	chunks[f.Index] = f.Chunk
	msg[f.MsgID] = chunks
	t.assembly[s] = msg

	t.log.Tracef("recv: %d/%d", len(chunks), f.Total)
	if len(chunks) < f.Total {
		// more fragments to come
		return
	}

	// assemble chunks of f.MsgID from peer s
	defer func() {
		delete(msg, f.MsgID)
		if len(msg) == 0 {
			delete(t.assembly, s)
		}
	}()
	var encMsg []byte
	if f.Total > 1 {
		var message []byte
		for i := 1; i <= f.Total; i++ {
			chunk, ok := chunks[i]
			if !ok {
				t.log.Warnf("missing fragment %d in msg %s from src %s => purge", i, f.MsgID, s)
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
