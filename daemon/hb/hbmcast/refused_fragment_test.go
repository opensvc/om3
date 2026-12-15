package hbmcast

import (
	"bytes"
	"encoding/json"
	"maps"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/util/plog"
)

// recvJSONFragment receives a fragment in the json framing, which carries
// any integer as index and total.
func (r *boundsTestRx) recvJSONFragment(ip string, port int, id uuid.UUID, index, total int, chunk []byte) {
	r.at = r.at.Add(time.Millisecond)
	src := &net.UDPAddr{IP: net.ParseIP(ip), Port: port}
	b, err := json.Marshal(fragment{MsgID: id.String(), Index: index, Total: total, Chunk: chunk})
	require.NoError(r.t, err)
	n := copy(r.buf, b)
	r.recv(src, n, r.buf)
}

// recvFramed receives a fragment in the json framing, or in the binary one.
func (r *boundsTestRx) recvFramed(asJSON bool, ip string, port int, id uuid.UUID, index, total int, chunk []byte) {
	if asJSON {
		r.recvJSONFragment(ip, port, id, index, total, chunk)
	} else {
		r.recvFragment(ip, port, id, index, total, chunk)
	}
}

// fedAt returns when each message of the source was last fed.
func (r *boundsTestRx) fedAt(ip string) map[string]time.Time {
	m := map[string]time.Time{}
	for id, pending := range r.assembly[net.ParseIP(ip).String()] {
		m[id] = pending.fedAt
	}
	return m
}

var refusedFragments = []struct {
	name         string
	index, total int
	json         bool
}{
	{name: "a total above MaxFragments", index: 1, total: MaxFragments + 1},
	{name: "a total of 0", index: 1, total: 0},
	{name: "a negative total", index: 1, total: -1, json: true},
	{name: "an index of 0", index: 0, total: 2},
	{name: "a negative index", index: -1, total: 2, json: true},
	{name: "an index above the total", index: 3, total: 2},
}

// A fragment that is refused and starts a message leaves the messages of
// its source as they are: it dropped the one fed least recently to make
// room, when the source had MaxMessages of them, before it was refused.
func TestAFragmentRefusedDropsNoOtherMessage(t *testing.T) {
	for _, tc := range refusedFragments {
		t.Run(tc.name, func(t *testing.T) {
			r := newBoundsTestRx(t)
			first, second := r.peerMessage()
			id := uuid.New()
			r.recvFramed(tc.json, "10.0.0.2", 40000, id, 1, 2, first)
			for i := 0; i < MaxMessages-1; i++ {
				r.recvFragment("10.0.0.2", 32768+i, uuid.New(), 1, 2, []byte("half a message"))
			}
			before := r.fedAt("10.0.0.2")
			require.Len(t, before, MaxMessages)

			for i := 0; i < 3*MaxMessages; i++ {
				r.recvFramed(tc.json, "10.0.0.2", 50000+i, uuid.New(), tc.index, tc.total, []byte("refused"))
			}
			assert.True(t, maps.Equal(before, r.fedAt("10.0.0.2")), "the messages of the source are those of before, fed when they were")

			r.recvFramed(tc.json, "10.0.0.2", 40000, id, 2, 2, second)
			assert.Len(t, r.cmdC, 1, "the message being received is delivered")
		})
	}
}

// A fragment that is refused and carries the id of a message being
// received leaves that message as it is: it dropped it, or completed it
// short of a fragment.
func TestAFragmentRefusedKeepsTheMessageItNames(t *testing.T) {
	for _, tc := range refusedFragments {
		t.Run(tc.name, func(t *testing.T) {
			r := newBoundsTestRx(t)
			first, second := r.peerMessage()
			id := uuid.New()
			r.recvFramed(tc.json, "10.0.0.2", 40000, id, 1, 2, first)
			before := r.fedAt("10.0.0.2")

			r.recvFramed(tc.json, "10.0.0.2", 50000, id, tc.index, tc.total, []byte("refused"))
			assert.True(t, maps.Equal(before, r.fedAt("10.0.0.2")), "the message is kept, fed when it was")

			r.recvFramed(tc.json, "10.0.0.2", 40000, id, 2, 2, second)
			assert.Len(t, r.cmdC, 1, "the message being received is delivered")
		})
	}
}

// A fragment that is refused creates no entry for a source that has none.
func TestAFragmentRefusedCreatesNoEntry(t *testing.T) {
	for _, tc := range refusedFragments {
		t.Run(tc.name, func(t *testing.T) {
			r := newBoundsTestRx(t)
			r.recvFramed(tc.json, "10.0.0.2", 50000, uuid.New(), tc.index, tc.total, []byte("refused"))
			assert.Empty(t, r.assembly, "sources kept")
		})
	}
}

// A flood of malformed datagrams is not a flood of log lines: past
// warnBurst warnings in a row, one is logged per warnEvery, and it says how
// many were dropped.
func TestTheWarningsAboutTheDatagramsReceivedAreRateLimited(t *testing.T) {
	r := newBoundsTestRx(t)
	var out bytes.Buffer
	r.log = plog.NewLogger(zerolog.New(&out))
	lines := func() []string {
		return strings.Split(strings.TrimSpace(out.String()), "\n")
	}
	for i := 0; i < 100; i++ {
		r.recvFragment("10.0.0.2", 32768, uuid.New(), 1, MaxFragments+1, []byte("x"))
	}
	assert.Len(t, lines(), warnBurst, "the warnings logged in a row")

	r.at = r.at.Add(warnEvery)
	r.recvFragment("10.0.0.2", 32768, uuid.New(), 1, MaxFragments+1, []byte("x"))
	all := lines()
	require.Len(t, all, warnBurst+1, "one more warning past warnEvery")
	assert.Contains(t, all[warnBurst], "(95 similar warnings dropped)")
}
