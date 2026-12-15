package hbmcast

import (
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/omcrypto"
)

// boundsTestRx is an assembly test receiver with a clock each fragment
// moves on by a millisecond.
type boundsTestRx struct {
	*rx
	t   *testing.T
	at  time.Time
	buf []byte
}

func newBoundsTestRx(t *testing.T) *boundsTestRx {
	r := &boundsTestRx{rx: newAssemblyTestRx(t), t: t, at: time.Unix(1000, 0), buf: make([]byte, MaxDatagramSize)}
	r.timeout = 15 * time.Second
	r.now = func() time.Time { return r.at }
	return r
}

func (r *boundsTestRx) recvFragment(ip string, port int, id uuid.UUID, index, total int, chunk []byte) {
	r.at = r.at.Add(time.Millisecond)
	src := &net.UDPAddr{IP: net.ParseIP(ip), Port: port}
	n := copy(r.buf, encodeFragment(id, index, total, chunk))
	r.recv(src, n, r.buf)
}

// peerMessage returns a message of node2, encrypted, cut in two halves.
func (r *boundsTestRx) peerMessage() ([]byte, []byte) {
	peer := omcrypto.New("node2", "c1", assemblyTestKeyer("0123456789abcdef0123456789abcdef"))
	enc, err := peer.Encrypt([]byte(`{"kind":"ping"}`))
	require.NoError(r.t, err)
	return enc[:len(enc)/2], enc[len(enc)/2:]
}

func (r *boundsTestRx) pending(ip string) int {
	return len(r.assembly[net.ParseIP(ip).String()])
}

// The messages that lost a fragment stay pending until the bound drops
// them. The bound spares the message being received: it ran on its second
// fragment, and dropped the first.
func TestTheBoundOfTheMessagesNeverCompletedSparesTheOneBeingReceived(t *testing.T) {
	r := newBoundsTestRx(t)
	for i := 0; i < MaxMessages; i++ {
		// the first fragment of two, the second lost
		r.recvFragment("10.0.0.2", 32768+i, uuid.New(), 1, 2, []byte("half a message"))
	}
	for i := 0; i < 3; i++ {
		first, second := r.peerMessage()
		id := uuid.New()
		r.recvFragment("10.0.0.2", 40000+i, id, 1, 2, first)
		r.recvFragment("10.0.0.2", 40000+i, id, 2, 2, second)
		assert.Lenf(t, r.cmdC, i+1, "message %d of two fragments received", i+1)
	}
	assert.LessOrEqual(t, r.pending("10.0.0.2"), MaxMessages, "messages kept")
}

// A message starting when the bound is reached drops the message fed least
// recently, not all of them: a message being received is dropped only by
// MaxMessages new messages between two of its fragments, where any new
// message past the bound dropped it before.
func TestTheBoundDropsTheMessageFedLeastRecently(t *testing.T) {
	r := newBoundsTestRx(t)
	old := make([]uuid.UUID, MaxMessages)
	for i := range old {
		old[i] = uuid.New()
		r.recvFragment("10.0.0.2", 32768+i, old[i], 1, 2, []byte("half a message"))
	}
	first, second := r.peerMessage()
	id := uuid.New()
	r.recvFragment("10.0.0.2", 40000, id, 1, 2, first)
	_, kept := r.assembly["10.0.0.2"][string(old[0][:])]
	assert.False(t, kept, "the message fed least recently is dropped")
	_, kept = r.assembly["10.0.0.2"][string(old[1][:])]
	assert.True(t, kept, "the others are kept")

	// fewer new messages than the bound between the two fragments
	for i := 0; i < MaxMessages-1; i++ {
		r.recvFragment("10.0.0.2", 50000+i, uuid.New(), 1, 2, []byte("flood"))
	}
	r.recvFragment("10.0.0.2", 40000, id, 2, 2, second)
	assert.Len(t, r.cmdC, 1, "the message being received is delivered")
	assert.LessOrEqual(t, r.pending("10.0.0.2"), MaxMessages, "messages kept")
}

// A message waiting for its next fragment longer than the heartbeat timeout
// is dropped, whatever source sends next: it lost a fragment, and a newer
// message replaced it.
func TestTheMessagesNeverCompletedAgeOut(t *testing.T) {
	r := newBoundsTestRx(t)
	r.recvFragment("10.0.0.2", 32768, uuid.New(), 1, 2, []byte("half a message"))
	r.recvFragment("10.0.0.3", 32768, uuid.New(), 1, 2, []byte("half a message"))
	assert.Equal(t, 1, r.pending("10.0.0.2"))

	r.at = r.at.Add(r.timeout / 2)
	r.recvFragment("10.0.0.4", 32768, uuid.New(), 1, 2, []byte("half a message"))
	assert.Equal(t, 1, r.pending("10.0.0.2"), "kept within the timeout")

	r.at = r.at.Add(r.timeout)
	r.recvFragment("10.0.0.4", 32769, uuid.New(), 1, 2, []byte("half a message"))
	assert.Zero(t, r.pending("10.0.0.2"), "dropped past the timeout")
	assert.Zero(t, r.pending("10.0.0.3"), "dropped past the timeout")
	_, kept := r.assembly["10.0.0.2"]
	assert.False(t, kept, "a source with no message is forgotten")
	assert.Equal(t, 1, r.pending("10.0.0.4"), "the message fed within the timeout is kept")
}
