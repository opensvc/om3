package omcrypto

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A malformed frame is refused with an error, never a panic, and the next
// frame is decrypted as usual. The frame comes from the network, and a
// heartbeat receiver decrypts it before it knows the sender: a frame with
// no iv, as "{}", made cipher.NewCBCDecrypter panic, and the panic stopped
// the daemon.
func TestAMalformedFrameIsRefusedWithoutPanic(t *testing.T) {
	m := &T{NodeName: "n1", ClusterName: "c1", Key: "0123456789abcdef0123456789abcdef", Version: 3, AltKey: "fedcba9876543210fedcba9876543210", AltVersion: 4}
	in := []byte(`{"kind":"ping","nodename":"n1","gen":{"n1":1}}`)
	enc, err := m.Encrypt(in)
	require.NoError(t, err)

	var env map[string]any
	require.NoError(t, json.Unmarshal(enc, &env))
	data := env["data"].(string)
	bad := func(mutate func(map[string]any)) []byte {
		c := map[string]any{}
		for k, v := range env {
			c[k] = v
		}
		mutate(c)
		b, err := json.Marshal(c)
		require.NoError(t, err)
		return b
	}
	for name, frame := range map[string][]byte{
		"empty envelope": []byte("{}"),
		"no iv":          bad(func(c map[string]any) { delete(c, "iv") }),
		"short iv":       bad(func(c map[string]any) { c["iv"] = base64.URLEncoding.EncodeToString([]byte("12345678")) }),
		"long iv":        bad(func(c map[string]any) { c["iv"] = base64.URLEncoding.EncodeToString(bytes.Repeat([]byte("x"), 32)) }),
		"bad iv":         bad(func(c map[string]any) { c["iv"] = "!" }),
		"not json":       []byte("{"),
		"no data":        bad(func(c map[string]any) { delete(c, "data") }),
		"not base64":     bad(func(c map[string]any) { c["data"] = "!!!" + data }),
		"corrupted":      bad(func(c map[string]any) { c["data"] = strings.Repeat("A", 24) + data[24:] }),
		"wrong key":      bad(func(c map[string]any) { c["gen"] = 4 }),
	} {
		assert.NotPanics(t, func() {
			_, _, err := m.DecryptWithNode(frame)
			assert.Error(t, err, name)
		}, name)
		out, node, err := m.DecryptWithNode(enc)
		require.NoError(t, err, name)
		assert.Equal(t, "n1", node, name)
		assert.Equal(t, in, out, name)
	}
}
