package shadowsocks

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"time"

	"github.com/saman1383/vpn/internal/socks5"
)

// clientRequest writes the SIP022 request header for dest to w and returns
// the stream writer that carries subsequent payload chunks together with the
// request salt (the server echoes it in its response). initial (the SOCKS5
// client's first bytes, if any) rides inside the variable chunk as early
// data.
func clientRequest(w io.Writer, method *Method, psk []byte, host string, port uint16, initial []byte) (*streamWriter, []byte, error) {
	salt, err := newSalt(method.KeySaltLength)
	if err != nil {
		return nil, nil, err
	}
	aead, err := method.NewAEAD(sessionSubKey(psk, salt, method.KeySaltLength))
	if err != nil {
		return nil, nil, err
	}
	sw := newStreamWriter(w, aead)

	addr := socks5.WriteAddr(nil, host, port)
	paddingLen := 0
	if len(initial) < maxPadding {
		n, err := rand.Int(rand.Reader, big.NewInt(maxPadding))
		if err != nil {
			return nil, nil, err
		}
		paddingLen = int(n.Int64()) + 1
	}
	varLen := len(addr) + 2 + paddingLen + len(initial)

	fixed := make([]byte, fixedRequestLength)
	fixed[0] = headerTypeClient
	binary.BigEndian.PutUint64(fixed[1:9], uint64(time.Now().Unix()))
	binary.BigEndian.PutUint16(fixed[9:11], uint16(varLen))

	variable := make([]byte, 0, varLen)
	variable = append(variable, addr...)
	variable = binary.BigEndian.AppendUint16(variable, uint16(paddingLen))
	variable = append(variable, make([]byte, paddingLen)...)
	variable = append(variable, initial...)

	if _, err := w.Write(salt); err != nil {
		return nil, nil, err
	}
	if err := sw.seal(fixed); err != nil {
		return nil, nil, err
	}
	if err := sw.seal(variable); err != nil {
		return nil, nil, err
	}
	return sw, salt, nil
}

// readServerResponse consumes the server's response header and returns the
// reader that carries the relayed bytes.
func readServerResponse(r io.Reader, method *Method, psk, clientSalt []byte) (*streamReader, error) {
	prefix := make([]byte, method.KeySaltLength+1+8+method.KeySaltLength+2+aeadOverhead)
	if _, err := io.ReadFull(r, prefix); err != nil {
		return nil, err
	}
	serverSalt := prefix[:method.KeySaltLength]
	fixedCipher := prefix[method.KeySaltLength:]

	aead, err := method.NewAEAD(sessionSubKey(psk, serverSalt, method.KeySaltLength))
	if err != nil {
		return nil, err
	}
	sr := newStreamReader(r, aead)
	fixed, err := aead.Open(sr.buf[:0], sr.nonce, fixedCipher, nil)
	if err != nil {
		return nil, errors.New("shadowsocks: bad server header")
	}
	increaseNonce(sr.nonce)
	if fixed[0] != headerTypeServer {
		return nil, errors.New("shadowsocks: unexpected header type")
	}
	if err := checkEpoch(binary.BigEndian.Uint64(fixed[1:9])); err != nil {
		return nil, err
	}
	echoed := fixed[9 : 9+method.KeySaltLength]
	for i := range echoed {
		if echoed[i] != clientSalt[i] {
			return nil, errors.New("shadowsocks: bad request salt echo")
		}
	}
	if varLen := int(binary.BigEndian.Uint16(fixed[9+method.KeySaltLength : 11+method.KeySaltLength])); varLen > 0 {
		chunk := make([]byte, varLen+aeadOverhead)
		if _, err := io.ReadFull(r, chunk); err != nil {
			return nil, err
		}
		plain, err := aead.Open(sr.buf[:0], sr.nonce, chunk, nil)
		if err != nil {
			return nil, errors.New("shadowsocks: bad initial response")
		}
		increaseNonce(sr.nonce)
		sr.cached = len(plain)
		sr.offset = 0
	}
	return sr, nil
}

// serverRequest reads and validates a client request header, returning the
// destination, the client salt (needed for the response echo), and the
// reader for the client's data chunks.
func serverRequest(r io.Reader, method *Method, psk []byte) (host string, port uint16, clientSalt []byte, sr *streamReader, early []byte, err error) {
	prefix := make([]byte, method.KeySaltLength+fixedRequestLength+aeadOverhead)
	if _, err = io.ReadFull(r, prefix); err != nil {
		return
	}
	clientSalt = prefix[:method.KeySaltLength]
	if !serverSalts.check(clientSalt) {
		err = errors.New("shadowsocks: salt reused")
		return
	}
	fixedCipher := prefix[method.KeySaltLength:]

	var aead cipher.AEAD
	aead, err = method.NewAEAD(sessionSubKey(psk, clientSalt, method.KeySaltLength))
	if err != nil {
		return
	}
	sr = newStreamReader(r, aead)
	var fixed []byte
	fixed, err = aead.Open(sr.buf[:0], sr.nonce, fixedCipher, nil)
	if err != nil {
		err = errors.New("shadowsocks: bad request header")
		return
	}
	increaseNonce(sr.nonce)
	if fixed[0] != headerTypeClient {
		err = errors.New("shadowsocks: unexpected header type")
		return
	}
	if err = checkEpoch(binary.BigEndian.Uint64(fixed[1:9])); err != nil {
		return
	}
	varLen := int(binary.BigEndian.Uint16(fixed[9:11]))
	if varLen == 0 {
		err = errors.New("shadowsocks: empty variable header")
		return
	}
	chunk := make([]byte, varLen+aeadOverhead)
	if _, err = io.ReadFull(r, chunk); err != nil {
		return
	}
	var plain []byte
	plain, err = aead.Open(sr.buf[:0], sr.nonce, chunk, nil)
	if err != nil {
		err = errors.New("shadowsocks: bad variable header")
		return
	}
	increaseNonce(sr.nonce)

	var offset int
	var consumed int
	host, port, consumed, err = socks5.ReadAddr(newByteReader(plain))
	if err != nil {
		return
	}
	offset = consumed
	if offset+2 > len(plain) {
		err = errors.New("shadowsocks: truncated variable header")
		return
	}
	paddingLen := int(binary.BigEndian.Uint16(plain[offset : offset+2]))
	offset += 2
	if offset+paddingLen > len(plain) {
		err = errors.New("shadowsocks: bad padding length")
		return
	}
	offset += paddingLen
	early = plain[offset:]
	// SIP022: a variable header with neither padding nor payload is invalid.
	if paddingLen == 0 && len(early) == 0 {
		err = errors.New("shadowsocks: header without padding or payload")
		return
	}
	sr.cached = 0
	sr.offset = 0
	err = nil
	return
}

// serverResponse writes the response header (echoing the client salt) and
// returns the writer for the server's data chunks.
func serverResponse(w io.Writer, method *Method, psk, clientSalt []byte) (*streamWriter, error) {
	salt, err := newSalt(method.KeySaltLength)
	if err != nil {
		return nil, err
	}
	aead, err := method.NewAEAD(sessionSubKey(psk, salt, method.KeySaltLength))
	if err != nil {
		return nil, err
	}
	sw := newStreamWriter(w, aead)

	fixed := make([]byte, 1+8+method.KeySaltLength+2)
	fixed[0] = headerTypeServer
	binary.BigEndian.PutUint64(fixed[1:9], uint64(time.Now().Unix()))
	copy(fixed[9:9+method.KeySaltLength], clientSalt)
	// varLen stays0: no initial response payload.

	if _, err := w.Write(salt); err != nil {
		return nil, err
	}
	if err := sw.seal(fixed); err != nil {
		return nil, err
	}
	return sw, nil
}

// byteReader adapts a byte slice to io.Reader for socks5.ReadAddr.
type byteReader struct {
	b []byte
}

func newByteReader(b []byte) *byteReader { return &byteReader{b: b} }

func (r *byteReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}
