package daemondata

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/opensvc/om3/v3/core/cluster"
	"github.com/opensvc/om3/v3/core/hbtype"
	"github.com/opensvc/om3/v3/core/node"
	"github.com/opensvc/om3/v3/daemon/msgbus"
)

const trustTestSecret = "the cluster secret"

// setTrustTestSecret sets the cluster secret the trusts are signed with,
// for the test.
func setTrustTestSecret(t *testing.T, secret string) {
	t.Helper()
	if cluster.ConfigData.IsSet() {
		prev := cluster.ConfigData.Get()
		t.Cleanup(func() { cluster.ConfigData.Set(prev) })
	}
	cfg := &cluster.Config{Nodes: []string{"n1", "n2"}}
	cfg.SetSecret(secret)
	cluster.ConfigData.Set(cfg)
}

func trustPublished(spy *tombstonePubSpy) []node.Trust {
	var l []node.Trust
	for _, m := range spy.msgs {
		if c, ok := m.(*msgbus.NodeTrustUpdated); ok {
			l = append(l, c.Value)
		}
	}
	return l
}

func trustMsg(at time.Duration, v *node.Trust) *hbtype.Msg {
	msg := ignoredMsg("ping", at)
	msg.Trust = v
	return msg
}

// The trust a peer says in the header of its messages is recorded and
// published on a change only, whatever the level of the peer; a message
// saying none, of an agent before it, tells nothing.
func TestThePeerTrustIsPublishedOnChange(t *testing.T) {
	setTrustTestSecret(t, trustTestSecret)
	spy := &tombstonePubSpy{}
	d := newPeerCompatTestData(spy)
	newCA := node.Trust{State: node.TrustNew, CAFingerprint: "ca2"}.Signed("n2", trustTestSecret)

	d.onReceiveHbMsg(trustMsg(time.Second, &newCA))
	d.onReceiveHbMsg(trustMsg(2*time.Second, &newCA))
	d.onReceiveHbMsg(ignoredMsg("ping", 3*time.Second))
	assert.Equal(t, []node.Trust{newCA}, trustPublished(spy))
	assert.Equal(t, &newCA, node.TrustData.GetByNode("n2"))

	adopted := node.Trust{State: node.TrustNew, CAFingerprint: "ca1"}.Signed("n2", trustTestSecret)
	d.onReceiveHbMsg(trustMsg(4*time.Second, &adopted))
	assert.Equal(t, []node.Trust{newCA, adopted}, trustPublished(spy))
}

// A trust whose mac is not the one of the cluster secret of this node is
// ignored: one signed with another secret, one signed for another node, one
// changed after it was signed, one unsigned.
func TestAPeerTrustOfAWrongMACIsIgnored(t *testing.T) {
	setTrustTestSecret(t, trustTestSecret)
	trust := node.Trust{State: node.TrustNew, CAFingerprint: "ca2", CertFingerprint: "cert2"}
	changed := trust.Signed("n2", trustTestSecret)
	changed.CertFingerprint = "another"
	for name, v := range map[string]node.Trust{
		"another secret":   trust.Signed("n2", "another secret"),
		"another node":     trust.Signed("n3", trustTestSecret),
		"changed":          changed,
		"unsigned":         trust,
		"a mac of garbage": {State: node.TrustNew, CAFingerprint: "ca2", MAC: "zz"},
	} {
		t.Run(name, func(t *testing.T) {
			spy := &tombstonePubSpy{}
			d := newPeerCompatTestData(spy)
			d.onReceiveHbMsg(trustMsg(time.Second, &v))
			assert.Empty(t, trustPublished(spy))
			assert.Nil(t, node.TrustData.GetByNode("n2"))
		})
	}
}

// The messages of this node say its trust pending, signed, until its
// listener published it, then the one published, and a change asks a
// message.
func TestTheLocalTrustIsSaid(t *testing.T) {
	setTrustTestSecret(t, trustTestSecret)
	d := newPeerCompatTestData(&tombstonePubSpy{})
	pending := d.hbTrust()
	assert.Equal(t, node.TrustPending, pending.State)
	assert.True(t, pending.Verify("n1", trustTestSecret))

	trust := node.Trust{State: node.TrustNew, CAFingerprint: "ca1"}.Signed("n1", trustTestSecret)
	d.onLocalTrustUpdated(&msgbus.NodeTrustUpdated{Node: "n2", Value: trust})
	assert.Equal(t, node.TrustPending, d.hbTrust().State, "the trust of a peer is not the one of this node")

	d.onLocalTrustUpdated(&msgbus.NodeTrustUpdated{Node: "n1", Value: trust})
	require.Equal(t, &trust, d.hbTrust())
	assert.True(t, d.needMsg)
}

// A peer dropped is forgotten, its trust with it, even when its data was
// never applied, as a peer of another data level.
func TestADroppedPeerTrustIsForgotten(t *testing.T) {
	setTrustTestSecret(t, trustTestSecret)
	d := newPeerCompatTestData(&tombstonePubSpy{})
	trust := node.Trust{State: node.TrustNew, CAFingerprint: "ca2"}.Signed("n2", trustTestSecret)
	d.onReceiveHbMsg(trustMsg(time.Second, &trust))
	require.NotNil(t, node.TrustData.GetByNode("n2"))
	require.Nil(t, node.MonitorData.GetByNode("n2"), "the data of the peer was never applied")

	d.forgetPeerTrust("n2")
	assert.Nil(t, node.TrustData.GetByNode("n2"))
}
