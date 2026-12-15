package hbmcast

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/core/omcrypto"
	"github.com/opensvc/om3/v3/daemon/hb/hbcrypto"
	"github.com/opensvc/om3/v3/util/plog"
)

type assemblyTestKeyer string

func (t assemblyTestKeyer) MainSecret() string       { return string(t) }
func (t assemblyTestKeyer) MainVersion() uint64      { return 1 }
func (t assemblyTestKeyer) AltSecret() string        { return "" }
func (t assemblyTestKeyer) AltSecretVersion() uint64 { return 0 }

func newAssemblyTestRx(t *testing.T) *rx {
	t.Helper()
	var p atomic.Pointer[omcrypto.T]
	p.Store(omcrypto.New("node1", "c1", assemblyTestKeyer("0123456789abcdef0123456789abcdef")))
	ctx := hbcrypto.ContextWithCrypto(context.Background(), &p)
	return &rx{
		ctx:      ctx,
		nodes:    []string{"node2"},
		assembly: make(map[string]msgMap),
		log:      plog.NewDefaultLogger(),
		cmdC:     make(chan interface{}, 10),
		msgC:     make(chan *hbtype.Msg, 10),
		crypto:   hbcrypto.LoaderFromContext(ctx),
		sent:     newSelfIDs(),
	}
}

// The sender uses a new socket for each message, so each comes from a new
// source port: the receiver keeps nothing of a message once it is whole.
// It kept an entry per source address and port, for the life of the daemon.
func TestTheAssemblyKeepsNothingOfAMessageReceived(t *testing.T) {
	r := newAssemblyTestRx(t)
	buf := make([]byte, MaxDatagramSize)
	for i := 0; i < 1000; i++ {
		src := &net.UDPAddr{IP: net.ParseIP("10.0.0.2"), Port: 32768 + i}
		// a message of one fragment, which does not decrypt
		n := copy(buf, encodeFragment(uuid.New(), 1, 1, []byte("not a message")))
		r.recv(src, n, buf)
	}
	assert.LessOrEqual(t, len(r.assembly), 1, "sources kept")
	kept := 0
	for _, msgs := range r.assembly {
		kept += len(msgs)
	}
	assert.Zero(t, kept, "messages kept")
}

// The fragments of a message never completed, one of them lost, are kept
// for a bounded number of messages of their sender, whatever the ports
// they came from.
func TestTheAssemblyBoundsTheMessagesNeverCompleted(t *testing.T) {
	r := newAssemblyTestRx(t)
	buf := make([]byte, MaxDatagramSize)
	for i := 0; i < 1000; i++ {
		src := &net.UDPAddr{IP: net.ParseIP("10.0.0.2"), Port: 32768 + i}
		// the first fragment of two, the second lost
		n := copy(buf, encodeFragment(uuid.New(), 1, 2, []byte("half a message")))
		r.recv(src, n, buf)
	}
	kept := 0
	for _, msgs := range r.assembly {
		kept += len(msgs)
	}
	assert.LessOrEqual(t, len(r.assembly), 1, "sources kept")
	assert.LessOrEqual(t, kept, MaxMessages+1, "messages kept")
}
