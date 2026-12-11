// Package shadowsocks implements the Shadowsocks2022 tunnel (SIP022): a
// two-role proxy speaking the "2022-blake3-*" AEAD ciphers. The server role
// is the abroad exit that listens for SS clients and dials the open
// internet; the client role is the Iran entry that exposes a local SOCKS5
// (see internal/socks5) and dials the server.
//
// Wire format — each direction is independent, with its own salt and
// session key:
//
//	salt (KeySaltLength bytes, clear)
//	AEAD fixed chunk:    request  [0x00][timestamp u64 BE][varLen u16 BE]
//	                     response [0x01][timestamp u64 BE][echo of request salt][varLen u16 BE]
//	AEAD variable chunk (request only, varLen bytes):
//	                     [SOCKS5 address][paddingLen u16 BE][padding][early data]
//	AEAD data chunks:    AEAD(uint16 BE length) followed by AEAD(payload)
//
// Every Seal/Open increments the12-byte nonce (least-significant byte
// first). Timestamps must be within ±30 seconds of the peer. Session subkeys
// come from BLAKE3 DeriveKey with context "shadowsocks 2022 session subkey"
// over PSK||salt. The variable chunk must carry either padding (≥1 byte) or
// early data — a server rejects a header with both empty.
//
// The protocol is implemented from the SIP022 specification as reflected in
// the Xray-core and sing-shadowsocks2 projects (both consulted for byte
// compatibility; no code is copied from either).
package shadowsocks

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/zeebo/blake3"
	"golang.org/x/crypto/chacha20poly1305"
)

// SIP022 constants.
const (
	headerTypeClient = 0x00
	headerTypeServer = 0x01

	// fixedRequestLength is the plaintext length of the request's fixed
	// chunk: type (1) + timestamp (8) + variable-chunk length (2).
	fixedRequestLength = 1 + 8 + 2

	// maxPadding is the largest random padding the client may add to the
	// variable chunk (inclusive upper bound used as rand.Intn+1).
	maxPadding = 900

	// maxPacket is the largest payload carried by one data chunk.
	maxPacket = 65535

	// epochWindow is the accepted clock skew, in seconds.
	epochWindow = 30

	// aeadOverhead is the GCM/ChaCha20-Poly1305 tag size.
	aeadOverhead = 16
)

// Method describes one SIP022 cipher.
type Method struct {
	Name          string
	KeySaltLength int
	NewAEAD       func(key []byte) (cipher.AEAD, error)
}

var methods = map[string]*Method{
	"2022-blake3-aes-128-gcm": {
		Name:          "2022-blake3-aes-128-gcm",
		KeySaltLength: 16,
		NewAEAD: func(key []byte) (cipher.AEAD, error) {
			block, err := aes.NewCipher(key)
			if err != nil {
				return nil, err
			}
			return cipher.NewGCM(block)
		},
	},
	"2022-blake3-aes-256-gcm": {
		Name:          "2022-blake3-aes-256-gcm",
		KeySaltLength: 32,
		NewAEAD: func(key []byte) (cipher.AEAD, error) {
			block, err := aes.NewCipher(key)
			if err != nil {
				return nil, err
			}
			return cipher.NewGCM(block)
		},
	},
	"2022-blake3-chacha20-poly1305": {
		Name:          "2022-blake3-chacha20-poly1305",
		KeySaltLength: 32,
		NewAEAD: func(key []byte) (cipher.AEAD, error) {
			return chacha20poly1305.New(key)
		},
	},
}

// LookupMethod returns the cipher registered under name.
func LookupMethod(name string) (*Method, error) {
	if name == "" {
		name = "2022-blake3-aes-128-gcm"
	}
	m, ok := methods[name]
	if !ok {
		return nil, fmt.Errorf("shadowsocks: unsupported method %q", name)
	}
	return m, nil
}

// ParseKey decodes the base64 PSK for method and checks its length.
func ParseKey(method *Method, password string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(password)
	if err != nil {
		return nil, errors.New("shadowsocks: password must be base64")
	}
	if len(key) != method.KeySaltLength {
		return nil, fmt.Errorf("shadowsocks: key must be %d bytes (got %d)", method.KeySaltLength, len(key))
	}
	return key, nil
}

// GenerateKey returns a fresh random base64 PSK for method — the panel
// shows it once at server creation and the client pastes the same value.
func GenerateKey(method *Method) (string, error) {
	key := make([]byte, method.KeySaltLength)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(key), nil
}

// sessionSubKey derives the per-salt AEAD key (SIP022 §3.1.1).
func sessionSubKey(psk, salt []byte, keyLength int) []byte {
	material := make([]byte, 0, len(psk)+len(salt))
	material = append(material, psk...)
	material = append(material, salt...)
	out := make([]byte, keyLength)
	blake3.DeriveKey("shadowsocks 2022 session subkey", material, out)
	return out
}

func newSalt(keyLength int) ([]byte, error) {
	salt := make([]byte, keyLength)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return salt, nil
}

func increaseNonce(nonce []byte) {
	for i := range nonce {
		nonce[i]++
		if nonce[i] != 0 {
			return
		}
	}
}

func checkEpoch(ts uint64) error {
	diff := time.Now().Unix() - int64(ts)
	if diff < 0 {
		diff = -diff
	}
	if diff > epochWindow {
		return errors.New("shadowsocks: timestamp outside allowed window")
	}
	return nil
}

// saltFilter is a tiny replay guard: a server refuses a request salt it has
// seen within the last minute (SIP022 requires salt uniqueness per key).
type saltFilter struct {
	mu   sync.Mutex
	seen map[string]int64
}

var serverSalts = &saltFilter{seen: make(map[string]int64)}

func (f *saltFilter) check(salt []byte) bool {
	now := time.Now().Unix()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.seen) > 4096 {
		for k, t := range f.seen {
			if now-t > 60 {
				delete(f.seen, k)
			}
		}
	}
	key := string(salt)
	if t, ok := f.seen[key]; ok && now-t <= 60 {
		return false
	}
	f.seen[key] = now
	return true
}
