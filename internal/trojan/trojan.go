// Package trojan implements the Trojan tunnel: a TLS-camouflaged proxy. To a
// DPI probe the connection is an ordinary TLS session to an ordinary server;
// inside the TLS application data the client sends:
//
//	hex(sha224(password))  — 56 ASCII characters
//	CRLF
//	CMD (0x01 = CONNECT)
//	SOCKS5 address (ATYP + ADDR + PORT)
//	CRLF
//	relayed bytes
//
// The server validates the hash in constant time, dials the requested
// destination, and relays raw bytes both ways — there is no response header.
// The password itself never travels; only its SHA-224 digest does. Both ends
// are implemented from the Trojan protocol specification as reflected in the
// trojan-go project (consulted for byte compatibility; no code copied).
package trojan

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// passwordHash returns the hex-encoded SHA-224 of password — the56-byte
// authentication string the protocol puts on the wire.
func passwordHash(password string) string {
	sum := sha256.Sum224([]byte(password))
	return hex.EncodeToString(sum[:])
}

// hashEqual compares auth (the wire string) against want in constant time.
func hashEqual(auth, want string) bool {
	if len(auth) != len(want) {
		return false
	}
	var v byte
	for i := 0; i < len(auth); i++ {
		v |= auth[i] ^ want[i]
	}
	return v == 0
}

const (
	// commandConnect is the only command this implementation serves.
	commandConnect = 0x01

	// headerReadTimeout bounds how long a client may take to send its
	// authentication header before the server hangs up.
	headerReadTimeout = 10 * time.Second
)

// crlf is the protocol's line terminator.
var crlf = []byte{0x0d, 0x0a}

// isCRLF reports whether b is the CRLF terminator.
func isCRLF(b []byte) bool { return len(b) == 2 && b[0] == 0x0d && b[1] == 0x0a }

// splitPassword normalizes a password the panel may receive with stray
// whitespace.
func splitPassword(p string) string { return strings.TrimSpace(p) }
