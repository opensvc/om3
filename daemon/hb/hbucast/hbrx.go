package hbucast

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/daemon/encryptconn"
	"github.com/opensvc/om3/v3/daemon/hb/hbaudit"
	"github.com/opensvc/om3/v3/daemon/hb/hbcrypto"
	"github.com/opensvc/om3/v3/daemon/hb/hbctrl"
	"github.com/opensvc/om3/v3/daemon/hb/hbdedup"
	"github.com/opensvc/om3/v3/util/plog"
)

type (
	// rx holds a hb unicast receiver
	rx struct {
		sync.WaitGroup

		// decodeErrors logs the peers whose messages decrypt and do not
		// decode.
		decodeErrors hbctrl.DecodeErrors
		ctx          context.Context
		id           string
		nodes        map[string]string
		addr         string
		port         string
		intf         string
		timeout      time.Duration

		name   string
		log    *plog.Logger
		cmdC   chan<- interface{}
		msgC   chan<- *hbtype.Msg
		cancel func()

		// dedup holds the frames the other hb links already delivered
		dedup *hbdedup.Cache

		// Track current connection per peer (peerAddr -> encryptconn.ConnNoder)
		// Accept loop is the only writer; handlers only read their own connection
		peerConns sync.Map
	}
)

var (
	msgMaxSize = 10000000 // max kind=full msg size
)

// ID implements the ID function of the Receiver interface for rx
func (t *rx) ID() string {
	return t.id
}

// Stop implements the Stop function of the Receiver interface for rx
func (t *rx) Stop() error {
	t.log.Tracef("cancelling")
	t.cancel()
	for node := range t.nodes {
		t.cmdC <- hbctrl.CmdDelWatcher{
			HbID:     t.id,
			Nodename: node,
		}
	}
	// Note: the active connections are closed by the accept loop when it
	// stops, so a handler blocked in ReadWithNode doesn't hold the shutdown
	// until its read deadline expires.
	t.Wait()
	t.log.Tracef("wait done")
	return nil
}

func (t *rx) streamPeerDesc(addr string) string {
	peer := hostOf(addr)
	listen := t.listenAddr()
	if t.intf != "" {
		return fmt.Sprintf("%s@%s ← %s", listen, t.intf, peer)
	}
	return fmt.Sprintf("%s ← %s", listen, peer)
}

// listenAddr returns the address the rx listens on, all the addresses of
// the node when its addr is not set, joined to its port the way an IPv6
// address needs, in brackets.
func (t *rx) listenAddr() string {
	return net.JoinHostPort(t.addr, t.port)
}

// hostOf returns the host of a peer address, which is its name or its address
// when it is joined to no port.
func hostOf(addr string) string {
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

// canonicalIP returns an IP address the way Go writes it, IPv4 for an
// IPv4-mapped IPv6 one, so the address of a connection and the address of a
// peer compare as text. A name, or anything else not an address, is returned
// as is.
func canonicalIP(s string) string {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return s
	}
	return ip.Unmap().String()
}

// Start implements the Start function of the Receiver interface for rx
//
// message from unexpected source addr connection are dropped (we only take care
// about messages from other cluster node)
func (t *rx) Start(cmdC chan<- interface{}, msgC chan<- *hbtype.Msg) error {
	ctx, cancel := context.WithCancel(t.ctx)
	t.cmdC = cmdC
	t.msgC = msgC
	t.cancel = cancel
	t.ctx = ctx

	auditName := strings.Replace(t.id, "hb#", "hb:", 1)
	hbaudit.EnableAudit(ctx, t.id, t.log, "hb", auditName, strings.TrimSuffix(auditName, ".rx"))

	t.log.Infof("starting: timeout %s", t.timeout)

	listenConfig := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			return c.Control(func(fd uintptr) {
				syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			})
		},
	}

	var (
		listener net.Listener
		err      error
	)

	for i := 1; i < 5; i++ {
		listener, err = listenConfig.Listen(t.ctx, "tcp", t.listenAddr())
		if err != nil {
			if strings.Contains(err.Error(), "address already in use") {
				delay := time.Duration(int(time.Millisecond) * 100 * i)
				t.log.Debugf("%s: retry in %s", err, delay)
				time.Sleep(delay)
				continue
			}
			cancel()
			return err
		}
		break
	}

	if listener == nil {
		// The port still in use after the tries: the context ends with
		// the start, or the audit it enabled leaks, at every retry of
		// the failed heartbeat.
		cancel()
		return err
	}

	started := make(chan bool)
	t.Add(1)
	go func() {
		defer t.Done()

		for node, addr := range t.nodes {
			cmdC <- hbctrl.CmdAddWatcher{
				HbID:     t.id,
				Nodename: node,
				Ctx:      ctx,
				Timeout:  t.timeout,
				Desc:     t.streamPeerDesc(addr),
			}
		}

		// peerIPs, and the set and list derived from it, are owned by this
		// accept loop, which refreshes them when an unknown address shows up.
		peerIPs := t.resolvePeerIPs(ctx, nil)
		resolvedAt := time.Now()
		otherNodeIPM, otherNodeIPL := peerIPSet(peerIPs)
		logExpected := func() {
			for node, addrs := range peerIPs {
				t.log.Infof("add expected %s address: %s", node, addrs)
			}
		}
		logExpected()

		var wg sync.WaitGroup
		wg.Add(1)
		go func(peerIPL []string) {
			defer wg.Done()
			select {
			case <-ctx.Done():
				t.log.Infof("closing listener %s for %s", t.listenAddr(), peerIPL)
				_ = listener.Close()
				time.Sleep(100 * time.Millisecond)
				t.cancel()
				return
			}
		}(otherNodeIPL)
		t.log.Infof("listen to %s for %s", t.listenAddr(), otherNodeIPL)
		started <- true
		// Decrypt through a loader, not through a snapshot of the crypto:
		// a connection outlives heartbeat secret rotations.
		crypto := hbcrypto.LoaderFromContext(ctx)
		t.dedup = hbdedup.CacheFromContext(ctx)
		for {
			conn, err := listener.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					break
				} else {
					t.log.Errorf("listener accept: %s", err)
					continue
				}
			}
			connAddr, _, err := net.SplitHostPort(conn.RemoteAddr().String())
			if err != nil {
				t.log.Warnf("%s", err)
				conn.Close()
				continue
			}
			connAddr = canonicalIP(connAddr)
			if _, ok := otherNodeIPM[connAddr]; !ok {
				// A connection from an unknown address is the signal that a
				// peer may have moved: the tx dials from the address its own
				// name resolves to, so the name we resolved at startup now
				// points elsewhere. Resolve again, rate limited so that a
				// stranger hammering the port can't turn into a lookup storm.
				if time.Since(resolvedAt) > t.timeout {
					resolvedAt = time.Now()
					peerIPs = t.resolvePeerIPs(ctx, peerIPs)
					if set, list := peerIPSet(peerIPs); !slices.Equal(list, otherNodeIPL) {
						otherNodeIPM, otherNodeIPL = set, list
						logExpected()
					}
				}
				if _, ok := otherNodeIPM[connAddr]; !ok {
					t.log.Warnf("unexpected connection from %s", connAddr)
					conn.Close()
					continue
				}
				t.log.Infof("accept connection from %s, a peer address changed", connAddr)
			}
			clearConn := encryptconn.New(conn, crypto)
			// Check if we already have a handler for this peer and close its connection
			// This is done atomically in the accept loop before starting new handler
			if oldConnI, hasOld := t.peerConns.Load(connAddr); hasOld {
				oldConn := oldConnI.(encryptconn.ConnNoder)
				t.log.Tracef("replacing existing connection from %s with new one", connAddr)
				// Close old connection; its handler will exit on next read with error
				oldConn.Close()
				t.peerConns.Delete(connAddr)
			}
			// Store new connection before starting handler to prevent race
			t.peerConns.Store(connAddr, clearConn)
			wg.Add(1)
			go func(peerAddr string, c encryptconn.ConnNoder) {
				defer wg.Done()
				defer c.Close()
				// Do NOT touch peerConns map - only accept loop manages it
				t.handleLoop(c, peerAddr)
			}(connAddr, clearConn)
		}
		// The accept loop is the only writer of peerConns and it is done:
		// no new connection can show up. Close the ones still tracked to
		// unblock their handler, which would otherwise sit in ReadWithNode
		// until its read deadline expires.
		t.peerConns.Range(func(key, value any) bool {
			t.peerConns.Delete(key)
			_ = value.(encryptconn.ConnNoder).Close()
			return true
		})
		wg.Wait()
		t.log.Infof("stopped %s", t.addr)
	}()
	<-started
	t.log.Infof("started %s", t.addr)
	return nil
}

// resolvePeerIPs returns the addresses of each peer node, indexed by node.
//
// A node whose lookup fails keeps the addresses it has in previous, so that
// a transient resolver failure doesn't empty the allow list the accept loop
// checks the connections against.
func (t *rx) resolvePeerIPs(ctx context.Context, previous map[string][]string) map[string][]string {
	resolver := net.Resolver{}
	peerIPs := make(map[string][]string, len(t.nodes))
	for node, addr := range t.nodes {
		addrs, err := resolver.LookupHost(ctx, hostOf(addr))
		if err != nil {
			if kept, ok := previous[node]; ok {
				t.log.Debugf("lookup %s: %s: keep the known addresses %s", node, err, kept)
				peerIPs[node] = kept
			} else {
				t.log.Debugf("lookup %s: %s", node, err)
			}
			continue
		}
		// A literal is returned as it is written, and a connection
		// address as Go writes it: FD01::11 would not be fd01::11.
		for i, a := range addrs {
			addrs[i] = canonicalIP(a)
		}
		slices.Sort(addrs)
		peerIPs[node] = slices.Compact(addrs)
	}
	return peerIPs
}

// peerIPSet returns the addresses of peerIPs as a set, to check the source
// address of a connection against, and as a sorted list, to log them and to
// tell two resolutions apart.
func peerIPSet(peerIPs map[string][]string) (map[string]struct{}, []string) {
	set := make(map[string]struct{})
	list := make([]string, 0)
	for _, addrs := range peerIPs {
		for _, addr := range addrs {
			if _, ok := set[addr]; ok {
				continue
			}
			set[addr] = struct{}{}
			list = append(list, addr)
		}
	}
	slices.Sort(list)
	return set, list
}

func (t *rx) handleLoop(conn encryptconn.ConnNoder, peerAddr string) {
	// Set a generous read deadline to prevent idle connections from blocking indefinitely.
	// This is long enough to cover the heartbeat interval (default 5s) with some margin.
	// The deadline will be reset before each read operation.
	deadline := t.timeout * 3
	if deadline < 10*time.Second {
		deadline = 10 * time.Second
	}
	t.log.Tracef("starting to read messages from %s", peerAddr)

	msgCount := 0
	logReadErr := func(err error) {
		switch {
		case errors.Is(err, io.EOF):
			// the peer closed the connection, it will reconnect
			t.log.Tracef("EOF from %s after %d messages", peerAddr, msgCount)
		case errors.Is(err, net.ErrClosed):
			// we closed the connection: peer reconnect, or stop
			t.log.Tracef("connection from %s closed after %d messages", peerAddr, msgCount)
		case errors.Is(err, os.ErrDeadlineExceeded):
			t.log.Warnf("no message from %s for %s, closing the connection", peerAddr, deadline)
		default:
			t.log.Warnf("read from %s failed after %d messages: %s", peerAddr, msgCount, err)
		}
	}
	for {
		// Check context before blocking on read
		select {
		case <-t.ctx.Done():
			t.log.Tracef("context cancelled, stopping after %d messages from %s", msgCount, peerAddr)
			return
		default:
		}

		// Set read deadline for this iteration
		if err := conn.SetReadDeadline(time.Now().Add(deadline)); err != nil {
			t.log.Warnf("failed to set read deadline for %s: %v", peerAddr, err)
			return
		}

		// Read will block until data arrives, connection is closed, or
		// deadline is reached. The returned frame is sized for the frame
		// read, so an idle connection retains nothing.
		frame, err := conn.Frame()
		if err != nil {
			logReadErr(err)
			return
		}
		msgCount++

		if !t.handleFrame(conn, peerAddr, frame, msgCount, logReadErr) {
			return
		}
	}
}

// handleFrame decodes a frame read from a peer and hands its message over
// to the daemon. It returns false when the connection is no longer to be
// read.
func (t *rx) handleFrame(conn encryptconn.ConnNoder, peerAddr string, frame []byte, msgCount int, logReadErr func(error)) bool {
	// Drop the frames another hb link already delivered, or is decoding,
	// before paying their decryption and decoding, which is the same
	// message decoded once per configured heartbeat otherwise. The peer is
	// alive on this link all the same, so its liveness is still reported.
	key := hbdedup.NewKey(frame)
	nodename, seen, claim := t.dedup.Begin(t.ctx, key)
	defer claim.End()
	if seen {
		t.log.Tracef("read %d bytes from node %s, already delivered by another hb (msg #%d)", len(frame), nodename, msgCount)
		select {
		case <-t.ctx.Done():
			t.log.Tracef("context done, stopping after %d messages", msgCount)
			return false
		case t.cmdC <- hbctrl.CmdSetPeerSuccess{Nodename: nodename, HbID: t.id, Success: true}:
		}
		return true
	}

	b, nodename, err := conn.DecryptFrame(frame)
	if err != nil {
		logReadErr(err)
		return false
	}

	if len(b) >= (msgMaxSize - 10000) {
		t.log.Warnf("read huge message from node %s:%s msg size: %d", nodename, peerAddr, len(b))
	}
	if _, ok := t.nodes[nodename]; !ok {
		t.log.Warnf("message from %s encrypted by %s, which is not a peer of this heartbeat", peerAddr, nodename)
		return false
	}

	// The message decrypted, so the node that encrypted it is alive,
	// whether or not this agent can read what it says.
	select {
	case <-t.ctx.Done():
		t.log.Tracef("context done, stopping after %d messages", msgCount)
		return false
	case t.cmdC <- hbctrl.CmdSetPeerSuccess{Nodename: nodename, HbID: t.id, Success: true}:
	}

	msg, err := hbtype.Decode(b)
	if err != nil {
		t.decodeErrors.Failed(t.log, nodename, err)
		return true
	}
	t.decodeErrors.Succeeded(t.log, nodename)
	t.log.Tracef("read %d bytes from node %s (kind=%s, msg #%d)", len(b), nodename, msg.Kind, msgCount)
	select {
	case <-t.ctx.Done():
		t.log.Tracef("context done while sending msg, stopping after %d messages", msgCount)
		return false
	case t.msgC <- &msg:
	}
	t.dedup.Delivered(key, msg.Nodename)
	return true
}

func newRx(ctx context.Context, name string, nodes map[string]string, addr, port, intf string, timeout time.Duration) *rx {
	id := name + ".rx"
	return &rx{
		ctx:     ctx,
		id:      id,
		nodes:   nodes,
		addr:    addr,
		port:    port,
		intf:    intf,
		timeout: timeout,
		log: plog.NewDefaultLogger().Attr("pkg", "daemon/hb/hbucast").
			Attr("hb_func", "rx").
			Attr("hb_name", name).
			Attr("hb_id", id).
			WithPrefix("daemon: hb: ucast: rx: " + name + ": "),
	}
}
