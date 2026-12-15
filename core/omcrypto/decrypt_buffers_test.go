package omcrypto

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testCrypto() *T {
	return &T{NodeName: "n1", ClusterName: "c1", Key: "0123456789abcdef0123456789abcdef", Version: 3, AltKey: "fedcba9876543210fedcba9876543210", AltVersion: 4}
}

// hbPayload returns a json document of about size bytes that compresses as
// a heartbeat message does: repeated keys, varying values.
func hbPayload(size int, seed int64) []byte {
	rnd := rand.New(rand.NewSource(seed))
	var bb bytes.Buffer
	bb.WriteString(`{"kind":"patch","nodename":"n2","events":[`)
	for i := 0; bb.Len() < size; i++ {
		if i > 0 {
			bb.WriteByte(',')
		}
		fmt.Fprintf(&bb, `{"kind":"InstanceStatusUpdated","id":%d,"data":{"path":"ns%d/svc/o%d","node":"n2","value":{"avail":"up","overall":"warn","updated_at":"2026-12-14T11:%02d:%02d.%09dZ","csum":"%016x","frozen_at":"0001-01-01T00:00:00Z"}}}`,
			i, rnd.Intn(5), rnd.Intn(70), rnd.Intn(60), rnd.Intn(60), rnd.Intn(1e9), rnd.Uint64())
	}
	bb.WriteString(`]}`)
	return bb.Bytes()
}

func TestDecryptReturnsWhatWasEncrypted(t *testing.T) {
	m := testCrypto()
	// The sizes go up and down: a buffer used for a large message is
	// used again for a small one.
	for i, size := range []int{1, 15, 16, 17, 100, 4000, 300000, 31, 4000, 2 << 20, 64, 4000} {
		in := hbPayload(size, int64(i))
		enc, err := m.Encrypt(in)
		require.NoError(t, err)
		out, node, err := m.DecryptWithNode(enc)
		require.NoError(t, err)
		assert.Equal(t, "n1", node)
		assert.True(t, bytes.Equal(in, out), "size %d", size)
		assert.Equal(t, len(out), cap(out), "the buffer returned is of the size of the message")
	}
}

// What a call returns is not modified by the calls that follow, nor by the
// caller scribbling on what another call returned.
func TestDecryptedMessagesDoNotShareTheirBuffer(t *testing.T) {
	m := testCrypto()
	in1, in2 := hbPayload(4000, 1), hbPayload(4000, 2)
	enc1, err := m.Encrypt(in1)
	require.NoError(t, err)
	enc2, err := m.Encrypt(in2)
	require.NoError(t, err)
	out1, _, err := m.DecryptWithNode(enc1)
	require.NoError(t, err)
	out2, _, err := m.DecryptWithNode(enc2)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(in1, out1))
	for i := range out2 {
		out2[i] = 'x'
	}
	out3, _, err := m.DecryptWithNode(enc1)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(in1, out1))
	assert.True(t, bytes.Equal(in1, out3))
}

// The frame is not modified: the heartbeat drivers hash it after.
func TestDecryptDoesNotModifyTheFrame(t *testing.T) {
	m := testCrypto()
	enc, err := m.Encrypt(hbPayload(4000, 1))
	require.NoError(t, err)
	was := bytes.Clone(enc)
	_, _, err = m.DecryptWithNode(enc)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(was, enc))
}

func TestDecryptIsConcurrencySafe(t *testing.T) {
	m := testCrypto()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				in := hbPayload(200+((g*977+i*131)%9000), int64(g*1000+i))
				enc, err := m.Encrypt(in)
				if !assert.NoError(t, err) {
					return
				}
				out, _, err := m.DecryptWithNode(enc)
				if !assert.NoError(t, err) {
					return
				}
				assert.True(t, bytes.Equal(in, out))
			}
		}()
	}
	wg.Wait()
}

// A message that fails leaves nothing of it to the next one.
func TestDecryptAfterAFailedMessage(t *testing.T) {
	m := testCrypto()
	in := hbPayload(4000, 1)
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
		"not json":       []byte("{"),
		"no data":        bad(func(c map[string]any) { delete(c, "data") }),
		"null data":      bad(func(c map[string]any) { c["data"] = nil }),
		"data not text":  bad(func(c map[string]any) { c["data"] = 12 }),
		"not base64":     bad(func(c map[string]any) { c["data"] = "!!!" + data }),
		"truncated":      bad(func(c map[string]any) { c["data"] = data[:len(data)/2&^3] }),
		"corrupted":      bad(func(c map[string]any) { c["data"] = strings.Repeat("A", 44) + data[44:] }),
		"unknown gen":    bad(func(c map[string]any) { c["gen"] = 9 }),
		"bad iv":         bad(func(c map[string]any) { c["iv"] = "!" }),
		"wrong key":      bad(func(c map[string]any) { c["gen"] = 4 }),
		"empty envelope": []byte("{}"),
	} {
		if !assert.NotPanics(t, func() {
			_, _, err := m.DecryptWithNode(frame)
			assert.Error(t, err, name)
		}, name) {
			continue
		}
		out, node, err := m.DecryptWithNode(enc)
		require.NoError(t, err, name)
		assert.Equal(t, "n1", node, name)
		assert.True(t, bytes.Equal(in, out), name)
	}
}

// A sender may escape the characters of the data: the message is the same.
func TestDecryptAnEscapedDataString(t *testing.T) {
	m := testCrypto()
	in := hbPayload(400, 1)
	enc, err := m.Encrypt(in)
	require.NoError(t, err)
	i := bytes.Index(enc, []byte(`"data":"`)) + len(`"data":"`)
	c := enc[i]
	escaped := append(append(bytes.Clone(enc[:i]), []byte(fmt.Sprintf(`\u%04x`, c))...), enc[i+1:]...)
	out, _, err := m.DecryptWithNode(escaped)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(in, out))
}

func benchmarkDecrypt(b *testing.B, size int) {
	m := testCrypto()
	enc, err := m.Encrypt(hbPayload(size, 1))
	require.NoError(b, err)
	b.SetBytes(int64(size))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, _, err := m.DecryptWithNode(enc); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecryptWithNode1k(b *testing.B)   { benchmarkDecrypt(b, 1000) }
func BenchmarkDecryptWithNode4k(b *testing.B)   { benchmarkDecrypt(b, 4000) }
func BenchmarkDecryptWithNode32k(b *testing.B)  { benchmarkDecrypt(b, 32000) }
func BenchmarkDecryptWithNode300k(b *testing.B) { benchmarkDecrypt(b, 300000) }
