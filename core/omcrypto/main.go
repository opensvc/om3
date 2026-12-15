// Package omcrypto is responsible for Message Encrypt, Decrypt, DecryptWithNode
package omcrypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/klauspost/compress/zlib"
)

type (
	encryptedMessage struct {
		ClusterName string `json:"clustername"`
		NodeName    string `json:"nodename"`
		IV          string `json:"iv"`
		Data        string `json:"data"`

		// Gen is the generation of the key that was used to encrypt the message.
		Gen uint64 `json:"gen"`
	}

	T struct {
		NodeName    string
		ClusterName string

		// Key is the current key used to encrypt data.
		Key string

		// Version indicates the generation number of the current encryption key.
		Version uint64

		// AltKey is an alternate encryption key that can be used to decrypt messages.
		// It is the previous or future key.
		AltKey string

		// AltVersion indicates the generation number of the next encryption key.
		AltVersion uint64
	}

	Keyer interface {
		MainSecret() string
		MainVersion() uint64
		AltSecret() string
		AltSecretVersion() uint64
	}
)

// EncryptDecrypter defines an interface for encryption and decryption operations with optional node identification support.
// DecryptWithNode decrypts the data, also returning the node name associated with the encryption process.
// Decrypt decrypts the data using the current encryption configuration and returns the result.
// Encrypt encrypts the data and outputs it in a secure format with metadata about the encryption.
type (
	EncryptDecrypter interface {
		DecryptWithNode(data []byte) ([]byte, string, error)
		Decrypt(data []byte) ([]byte, error)
		Encrypt(data []byte) ([]byte, error)
	}
)

var (
	// assert T implements EncryptDecrypter interface
	_ = EncryptDecrypter(&T{})
)

func New(nodename, clusterName string, sec Keyer) *T {
	return &T{
		NodeName:    nodename,
		ClusterName: clusterName,
		Version:     sec.MainVersion(),
		Key:         sec.MainSecret(),
		AltVersion:  sec.AltSecretVersion(),
		AltKey:      sec.AltSecret(),
	}
}

func (m *T) assertValid() {
	if m.ClusterName == "" {
		panic("NewMessage: unexpected empty cluster name")
	}
	if m.Key == "" {
		panic("NewMessage: unexpected empty key")
	}
}

// DecryptWithNode Decrypt the message
//
// returns decodedMsg []byte, encryptorNodename string, error
func (m *T) DecryptWithNode(data []byte) ([]byte, string, error) {
	m.assertValid()
	if len(data) == 0 {
		// fast return, Unmarshal will fail
		return nil, "", io.EOF
	}
	var (
		b, key []byte
	)
	sc := scratchPool.Get().(*scratch)
	defer putScratch(sc)
	msg := &sc.msg
	err := json.Unmarshal(data, msg)
	if err != nil {
		return nil, "", fmt.Errorf("analyse message unmarshal failure: %w", err)
	}
	if msg.Gen == 0 || msg.Gen == m.Version {
		key = []byte(m.Key)
	} else if msg.Gen == m.AltVersion {
		key = []byte(m.AltKey)
	} else {
		return nil, "", fmt.Errorf("can't decrypt message with secret version %d", msg.Gen)
	}
	// TODO: test nodename and clustername, plug blacklist
	b, err = decodeWith(sc, key)
	if err != nil {
		return nil, "", fmt.Errorf("analyse message decode failure: %w", err)
	}
	return b, msg.NodeName, err
}

// receivedMessage is the encryptedMessage as DecryptWithNode reads it: the
// same fields, the data decoded from its base64 text as it is read.
type receivedMessage struct {
	ClusterName string  `json:"clustername"`
	NodeName    string  `json:"nodename"`
	IV          string  `json:"iv"`
	Data        b64Data `json:"data"`
	Gen         uint64  `json:"gen"`
}

// b64Data is a json string holding base64 text, in the url alphabet, decoded
// into the bytes it holds, whose capacity is used again.
//
// Read as a string, the text was allocated once as the string and once
// more decoded: it is a third longer than the encrypted message.
type b64Data struct {
	b []byte
}

func (t *b64Data) UnmarshalJSON(text []byte) error {
	if len(text) < 2 || text[0] != '"' || text[len(text)-1] != '"' {
		// null, or not a string: no data, as the string field read.
		if string(text) == "null" {
			t.b = t.b[:0]
			return nil
		}
		return fmt.Errorf("data is not a json string")
	}
	text = text[1 : len(text)-1]
	if bytes.IndexByte(text, '\\') >= 0 {
		// The base64 alphabet needs no escape, but a sender is free to
		// escape all the same.
		var s string
		if err := json.Unmarshal(append(append([]byte{'"'}, text...), '"'), &s); err != nil {
			return err
		}
		text = []byte(s)
	}
	n := base64.URLEncoding.DecodedLen(len(text))
	if cap(t.b) < n {
		t.b = make([]byte, n)
	}
	n, err := base64.URLEncoding.Decode(t.b[:n], text)
	t.b = t.b[:n]
	return err
}

// scratch is the buffers a message is decoded with: the encrypted message,
// decrypted in place, and what it decompresses to, copied to the buffer
// returned once its size is known.
//
// The buffers were allocated for each message: the encrypted one twice, and
// the decompressed one about four times over, grown by io.ReadAll from 512
// bytes. Nothing of a scratch is returned to the caller.
type scratch struct {
	msg   receivedMessage
	plain bytes.Buffer
}

// maxPooledScratch is the size of the buffers of a scratch past which it is
// not pooled: a full message of a large cluster must not stay allocated for
// the patches that follow.
const maxPooledScratch = 1 << 20

var scratchPool = sync.Pool{New: func() any { return new(scratch) }}

func putScratch(t *scratch) {
	if cap(t.msg.Data.b) > maxPooledScratch || t.plain.Cap() > maxPooledScratch {
		return
	}
	data := t.msg.Data.b[:0]
	t.msg = receivedMessage{Data: b64Data{b: data}}
	t.plain.Reset()
	scratchPool.Put(t)
}

// Decrypt decrypts the message, if the nodename found in the message is a
// cluster node.
func (m *T) Decrypt(data []byte) ([]byte, error) {
	m.assertValid()
	b, _, err := m.DecryptWithNode(data)
	return b, err
}

// Encrypt encrypts the message and returns a json with head keys describing
// the sender, and embedding the AES-encypted + Base64-encoded data.
func (m *T) Encrypt(data []byte) ([]byte, error) {
	m.assertValid()
	var (
		encoded   string
		encodedIV string
		err       error
	)
	key := []byte(m.Key)
	if encoded, encodedIV, err = encode(data, key); err != nil {
		return nil, err
	}
	msg := &encryptedMessage{
		ClusterName: m.ClusterName,
		NodeName:    m.NodeName,
		IV:          encodedIV,
		Data:        encoded,
		Gen:         m.Version,
	}
	return json.Marshal(msg)
}

// decodeWith decrypts and decompresses the message read in sc, and returns
// the result in a buffer of its own.
func decodeWith(sc *scratch, key []byte) ([]byte, error) {
	decodedIV, err := base64.URLEncoding.DecodeString(sc.msg.IV)
	if err != nil {
		return nil, err
	}
	// decrypted in place, as decode does
	decoded, err := decrypt(sc.msg.Data.b, key, decodedIV)
	if err != nil {
		return nil, err
	}
	if err := decompressTo(&sc.plain, decoded); err != nil {
		return nil, err
	}
	b := make([]byte, sc.plain.Len())
	copy(b, sc.plain.Bytes())
	return b, nil
}

func encode(data []byte, key []byte) (string, string, error) {
	var (
		b   []byte
		iv  []byte
		err error
	)
	b, err = compress(data)
	if err != nil {
		return "", "", err
	}
	b, iv, err = encrypt(b, key)
	if err != nil {
		return "", "", err
	}
	encoded := base64.URLEncoding.EncodeToString(b)
	encodedIV := base64.URLEncoding.EncodeToString(iv)
	return encoded, encodedIV, nil
}

func decrypt(b []byte, key []byte, iv []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	// The iv comes from the frame, which anyone able to send one to a
	// receiver writes: cipher.NewCBCDecrypter panics on an iv of another
	// length than the block size.
	if len(iv) != aes.BlockSize {
		return nil, fmt.Errorf("iv length %d is not the block size %d", len(iv), aes.BlockSize)
	}
	if len(b)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("cipherText is not a multiple of the block size")
	}
	mode := cipher.NewCBCDecrypter(block, iv)
	mode.CryptBlocks(b, b)
	return unpadPKCSS(b, aes.BlockSize)
}

func encrypt(b []byte, key []byte) ([]byte, []byte, error) {
	iv := newIV()
	padded := padPKCSS(b, aes.BlockSize, len(b))
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	ciphertext := make([]byte, len(padded))
	mode := cipher.NewCBCEncrypter(block, iv)
	mode.CryptBlocks(ciphertext, padded)
	return ciphertext, iv, nil
}

func unpadPKCSS(b []byte, blockSize int) ([]byte, error) {
	if blockSize < 1 {
		return nil, fmt.Errorf("block size too small")
	}
	if len(b)%blockSize != 0 {
		return nil, fmt.Errorf("data isn't aligned to blockSize")
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("data is empty")
	}
	paddingLength := int(b[len(b)-1])
	if paddingLength > len(b) {
		return nil, fmt.Errorf("the PKCSS padding (%d) is longer than message (%d)", paddingLength, len(b))
	}
	for _, el := range b[len(b)-paddingLength:] {
		if el != byte(paddingLength) {
			return nil, fmt.Errorf("padding had malformed entry '%x', expected '%x'", paddingLength, el)
		}
	}
	return b[:len(b)-paddingLength], nil
}

func padPKCSS(b []byte, blockSize int, after int) []byte {
	padding := (blockSize - len(b)%blockSize)
	padtext := bytes.Repeat([]byte{byte(padding)}, padding)
	return append(b, padtext...)
}

func newIV() []byte {
	b := make([]byte, 16)
	rand.Read(b)
	return b
}

// zlibWriterPool and zlibReaderPool hold the zlib codec state across calls.
//
// A zlib writer carries about 800KB of compressor state, and a reader its
// window and huffman tables. Allocating them per message made the compression
// of the heartbeat messages the largest source of garbage in the daemon, and
// the collection of that garbage a measurable share of its idle cpu. Both
// types are documented as resettable for reuse.
//
// The klauspost codec writes the same zlib format, read by the standard
// library and by older agents. At its BestSpeed level it compresses a
// heartbeat message in about a third of the time of the standard codec, for
// an output about 6% larger: at its default level it costs as much as the
// standard one. Close flushes, so the writer is not flushed before.
var (
	zlibWriterPool = sync.Pool{
		New: func() any {
			w, _ := zlib.NewWriterLevel(io.Discard, zlib.BestSpeed)
			return w
		},
	}

	zlibReaderPool = sync.Pool{}
)

func compress(b []byte) ([]byte, error) {
	var bb bytes.Buffer
	w := zlibWriterPool.Get().(*zlib.Writer)
	defer func() {
		// don't keep the pooled writer pointing at the local buffer
		w.Reset(io.Discard)
		zlibWriterPool.Put(w)
	}()
	w.Reset(&bb)
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return bb.Bytes(), nil
}

// decompressTo decompresses b into w.
func decompressTo(w *bytes.Buffer, b []byte) error {
	bb := bytes.NewReader(b)
	r, pooled := zlibReaderPool.Get().(io.ReadCloser)
	if !pooled {
		var err error
		if r, err = zlib.NewReader(bb); err != nil {
			return err
		}
	}
	defer zlibReaderPool.Put(r)
	if pooled {
		if err := r.(zlib.Resetter).Reset(bb, nil); err != nil {
			return err
		}
	}
	_, err := w.ReadFrom(r)
	return err
}

func decompress(b []byte) ([]byte, error) {
	// a *bytes.Reader is a flate.Reader, so the zlib reader wraps it in no
	// buffer of its own
	bb := bytes.NewReader(b)

	r, pooled := zlibReaderPool.Get().(io.ReadCloser)
	if !pooled {
		var err error
		if r, err = zlib.NewReader(bb); err != nil {
			return nil, err
		}
	}
	defer zlibReaderPool.Put(r)
	if pooled {
		// Reset zeroes the reader but for the decompressor state it is
		// pooled for, so a reader stays reusable even after a failed reset
		if err := r.(zlib.Resetter).Reset(bb, nil); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(r)
}
