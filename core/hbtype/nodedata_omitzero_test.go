package hbtype

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/agentinfo"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/core/omcrypto"
)

type benchKeys struct{}

func (benchKeys) MainSecret() string       { return "3aaf0dae606241b89b701eeb8cc7e89c" }
func (benchKeys) MainVersion() uint64      { return 1 }
func (benchKeys) AltSecret() string        { return "" }
func (benchKeys) AltSecretVersion() uint64 { return 0 }

func idleMsg(kind string) Msg {
	trust := node.Trust{
		State:           "trusted",
		CAFingerprint:   strings.Repeat("ab", 32),
		CertFingerprint: strings.Repeat("cd", 32),
		CANotBefore:     time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC),
	}.Signed("dev2n1", "secret")
	msg := Msg{
		DataCompat: agentinfo.DataCompat,
		Agent:      agentinfo.Local(),
		Kind:       kind,
		Nodename:   "dev2n1",
		RunID:      "3a0b0ba4-6d3c-4c61-a4b1-2f0f0f0f0f0f",
		Gen:        node.Gen{"dev2n1": 1234, "dev2n2": 2345, "dev2n3": 3456},
		UpdatedAt:  time.Now(),
		Trust:      &trust,
	}
	if kind == "patch" {
		// what an idle node says: the gens it merged
		msg.Events = map[string][]event.Event{
			"1234": {{Kind: "NodeStatusGenUpdates", ID: 1, At: time.Now(), Data: json.RawMessage(`{"node":"dev2n1","gen":{"dev2n1":1234,"dev2n2":2345,"dev2n3":3456}}`)}},
		}
	}
	return msg
}

// A message with no node data, a ping or a patch, does not say the node
// data: it said the zero value of every field of it, 2.4 kB a message.
func TestNodeDataIsSaidByAFullOnly(t *testing.T) {
	for _, kind := range []string{"ping", "patch"} {
		b, err := json.Marshal(idleMsg(kind))
		require.NoError(t, err)
		assert.NotContains(t, string(b), `"node_data"`, kind)
		out, err := Decode(b)
		require.NoError(t, err)
		assert.Equal(t, kind, out.Kind)
		assert.Equal(t, node.Gen{"dev2n1": 1234, "dev2n2": 2345, "dev2n3": 3456}, out.Gen)
		assert.Nil(t, out.NodeData.Instance)
	}
	full := idleMsg("full")
	full.NodeData = node.Node{Monitor: node.Monitor{State: node.MonitorStateIdle}}
	b, err := json.Marshal(full)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"node_data"`)
	out, err := Decode(b)
	require.NoError(t, err)
	assert.Equal(t, node.MonitorStateIdle, out.NodeData.Monitor.State)
}

// A message of an agent saying the zero node data still decodes.
func TestDecodeAMessageSayingTheZeroNodeData(t *testing.T) {
	type legacy struct {
		Msg
		NodeData node.Node `json:"node_data"`
	}
	b, err := json.Marshal(legacy{Msg: idleMsg("patch")})
	require.NoError(t, err)
	require.Contains(t, string(b), `"node_data"`)
	out, err := Decode(b)
	require.NoError(t, err)
	assert.Equal(t, "patch", out.Kind)
	assert.Len(t, out.Events["1234"], 1)
}

func legacyJSON(tb testing.TB, msg Msg) []byte {
	type legacy struct {
		Msg
		NodeData node.Node `json:"node_data"`
	}
	b, err := json.Marshal(legacy{Msg: msg})
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

func TestSizes(t *testing.T) {
	c := omcrypto.New("dev2n1", "reliable-leopard", benchKeys{})
	for _, kind := range []string{"ping", "patch"} {
		msg := idleMsg(kind)
		cur, _ := json.Marshal(msg)
		old := legacyJSON(t, msg)
		curEnc, _ := c.Encrypt(cur)
		oldEnc, _ := c.Encrypt(old)
		t.Logf("%s: json %d -> %d bytes, encrypted frame %d -> %d bytes (+24 of mcast header)", kind, len(old), len(cur), len(oldEnc), len(curEnc))
	}
}

func benchTx(b *testing.B, legacy bool) {
	c := omcrypto.New("dev2n1", "reliable-leopard", benchKeys{})
	msg := idleMsg("patch")
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var j []byte
		if legacy {
			j = legacyJSON(b, msg)
		} else {
			j, _ = json.Marshal(msg)
		}
		if _, err := c.Encrypt(j); err != nil {
			b.Fatal(err)
		}
	}
}

func benchRx(b *testing.B, legacy bool) {
	c := omcrypto.New("dev2n1", "reliable-leopard", benchKeys{})
	msg := idleMsg("patch")
	var j []byte
	if legacy {
		j = legacyJSON(b, msg)
	} else {
		j, _ = json.Marshal(msg)
	}
	frame, _ := c.Encrypt(j)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		plain, _, err := c.DecryptWithNode(frame)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := Decode(plain); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTxZeroNodeData(b *testing.B) { benchTx(b, true) }
func BenchmarkTxNoNodeData(b *testing.B)   { benchTx(b, false) }
func BenchmarkRxZeroNodeData(b *testing.B) { benchRx(b, true) }
func BenchmarkRxNoNodeData(b *testing.B)   { benchRx(b, false) }
