package shadowsocks

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"io"
)

// streamWriter emits SIP022 data chunks: AEAD(uint16 length) followed by
// AEAD(payload), sharing one incrementing nonce.
type streamWriter struct {
	w     io.Writer
	aead  cipher.AEAD
	nonce []byte
}

func newStreamWriter(w io.Writer, aead cipher.AEAD) *streamWriter {
	return &streamWriter{w: w, aead: aead, nonce: make([]byte, aead.NonceSize())}
}

// seal encrypts plain and writes it as one AEAD unit, advancing the nonce.
func (s *streamWriter) seal(plain []byte) error {
	out := s.aead.Seal(nil, s.nonce, plain, nil)
	increaseNonce(s.nonce)
	_, err := s.w.Write(out)
	return err
}

// Write makes streamWriter an io.Writer for io.Copy: every Write becomes
// one or more data chunks.
func (s *streamWriter) Write(p []byte) (int, error) {
	if err := s.writeChunk(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// writeChunk splits payload into maxPacket-sized data chunks.
func (s *streamWriter) writeChunk(payload []byte) error {
	for len(payload) > 0 {
		n := len(payload)
		if n > maxPacket {
			n = maxPacket
		}
		var lenBuf [2]byte
		binary.BigEndian.PutUint16(lenBuf[:], uint16(n))
		if err := s.seal(lenBuf[:]); err != nil {
			return err
		}
		if err := s.seal(payload[:n]); err != nil {
			return err
		}
		payload = payload[n:]
	}
	return nil
}

// streamReader consumes SIP022 data chunks produced by writeChunk.
type streamReader struct {
	r     io.Reader
	aead  cipher.AEAD
	nonce []byte

	buf    []byte
	cached int
	offset int
}

func newStreamReader(r io.Reader, aead cipher.AEAD) *streamReader {
	return &streamReader{
		r:     r,
		aead:  aead,
		nonce: make([]byte, aead.NonceSize()),
		buf:   make([]byte, maxPacket+aead.Overhead()),
	}
}

func (s *streamReader) readChunk() error {
	lenBuf := make([]byte, 2+s.aead.Overhead())
	if _, err := io.ReadFull(s.r, lenBuf); err != nil {
		return err
	}
	plain, err := s.aead.Open(s.buf[:0], s.nonce, lenBuf, nil)
	if err != nil {
		return errors.New("shadowsocks: bad chunk length")
	}
	increaseNonce(s.nonce)
	payloadLen := int(binary.BigEndian.Uint16(plain))
	if payloadLen == 0 || payloadLen > maxPacket {
		return errors.New("shadowsocks: invalid chunk length")
	}
	chunk := make([]byte, payloadLen+s.aead.Overhead())
	if _, err := io.ReadFull(s.r, chunk); err != nil {
		return err
	}
	plain, err = s.aead.Open(s.buf[:0], s.nonce, chunk, nil)
	if err != nil {
		return errors.New("shadowsocks: bad chunk payload")
	}
	increaseNonce(s.nonce)
	s.cached = len(plain)
	s.offset = 0
	return nil
}

func (s *streamReader) Read(p []byte) (int, error) {
	if s.cached == 0 {
		if err := s.readChunk(); err != nil {
			return 0, err
		}
	}
	n := copy(p, s.buf[s.offset:s.offset+s.cached])
	s.cached -= n
	s.offset += n
	return n, nil
}
