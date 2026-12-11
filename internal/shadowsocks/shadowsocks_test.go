package shadowsocks

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"

	"github.com/saman1383/vpn/internal/socks5"
)

func TestGenerateAndParseKey(t *testing.T) {
	method, err := LookupMethod("2022-blake3-aes-128-gcm")
	if err != nil {
		t.Fatal(err)
	}
	pw, err := GenerateKey(method)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ParseKey(method, pw)
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 16 {
		t.Fatalf("key length = %d, want 16", len(key))
	}
	if _, err := ParseKey(method, "not-base64!!"); err == nil {
		t.Fatal("expected error for non-base64 password")
	}
	if _, err := ParseKey(method, "c2hvcnQ="); err == nil {
		t.Fatal("expected error for wrong key length")
	}
}

func TestLookupMethodDefaultsAndRejects(t *testing.T) {
	m, err := LookupMethod("")
	if err != nil || m.Name != "2022-blake3-aes-128-gcm" {
		t.Fatalf("default method = %v, %v", m, err)
	}
	if _, err := LookupMethod("aes-256-cfb"); err == nil {
		t.Fatal("legacy ciphers must be rejected")
	}
}

func TestSessionSubKeyDependsOnSalt(t *testing.T) {
	psk := make([]byte, 16)
	salt1 := make([]byte, 16)
	salt2 := make([]byte, 16)
	if _, err := rand.Read(salt1); err != nil {
		t.Fatal(err)
	}
	copy(salt2, salt1)
	salt2[0] ^= 0xff
	k1 := sessionSubKey(psk, salt1, 16)
	k2 := sessionSubKey(psk, salt2, 16)
	if bytes.Equal(k1, k2) {
		t.Fatal("different salts must derive different keys")
	}
	k1b := sessionSubKey(psk, salt1, 16)
	if !bytes.Equal(k1, k1b) {
		t.Fatal("derivation must be deterministic")
	}
}

// startEcho listens on a local port that echoes everything back.
func startEcho(t *testing.T) (addr string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close(); <-done }
}

// startSSServer runs the production server handler on an ephemeral port.
func startSSServer(t *testing.T, method *Method, psk []byte) (addr string, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleServerConn(c, method, psk)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close(); <-done }
}

// socks5Connect performs a SOCKS5 CONNECT handshake against addr for target
// and returns the established connection.
func socks5Connect(t *testing.T, addr, target string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(c, reply); err != nil {
		t.Fatal(err)
	}
	if reply[0] != 0x05 || reply[1] != 0x00 {
		t.Fatalf("auth reply = %v", reply)
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		t.Fatal(err)
	}
	var port uint16
	for _, ch := range portStr {
		port = port*10 + uint16(ch-'0')
	}
	req := socks5.WriteAddr([]byte{0x05, 0x01, 0x00}, host, port)
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	resp := make([]byte, 10)
	if _, err := io.ReadFull(c, resp); err != nil {
		t.Fatal(err)
	}
	if resp[1] != 0x00 {
		t.Fatalf("connect reply = %v", resp)
	}
	return c
}

func TestEndToEnd(t *testing.T) {
	for _, name := range []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305"} {
		t.Run(name, func(t *testing.T) {
			method, err := LookupMethod(name)
			if err != nil {
				t.Fatal(err)
			}
			pw, err := GenerateKey(method)
			if err != nil {
				t.Fatal(err)
			}
			psk, err := ParseKey(method, pw)
			if err != nil {
				t.Fatal(err)
			}

			echoAddr, stopEcho := startEcho(t)
			defer stopEcho()
			ssAddr, stopSS := startSSServer(t, method, psk)
			defer stopSS()

			srv, err := socks5.NewServer("127.0.0.1", 0, ClientHandler(method, psk, ssAddr))
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			go func() { _ = srv.Serve() }()

			conn := socks5Connect(t, srv.Addr().String(), echoAddr)
			defer conn.Close()

			// Small request/response exercises the handshake plus early
			// data paths in both directions.
			if _, err := conn.Write([]byte("hello sip022")); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, len("hello sip022"))
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(conn, buf); err != nil {
				t.Fatalf("small echo: %v", err)
			}
			if string(buf) != "hello sip022" {
				t.Fatalf("small echo = %q", buf)
			}

			// A payload larger than one chunk (maxPacket = 65535) exercises
			// the length-prefixed chunk loop.
			big := make([]byte, 200_000)
			if _, err := rand.Read(big); err != nil {
				t.Fatal(err)
			}
			go func() {
				_, _ = conn.Write(big)
			}()
			got := make([]byte, len(big))
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			if _, err := io.ReadFull(conn, got); err != nil {
				t.Fatalf("big echo: %v", err)
			}
			if !bytes.Equal(big, got) {
				t.Fatal("big echo mismatch")
			}
		})
	}
}

// TestReplaySaltRejected ensures a server refuses a repeated request salt.
func TestReplaySaltRejected(t *testing.T) {
	method, _ := LookupMethod("2022-blake3-aes-128-gcm")
	pw, _ := GenerateKey(method)
	psk, _ := ParseKey(method, pw)

	// Craft one request, feed it twice: the second must be refused.
	makeRequest := func() []byte {
		var buf bytes.Buffer
		sw, salt, err := clientRequest(&buf, method, psk, "127.0.0.1", 9, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = sw
		_ = salt
		return buf.Bytes()
	}
	first := makeRequest()
	gotSalt := first[:method.KeySaltLength]
	if !serverSalts.check(gotSalt) {
		t.Fatal("first use of salt must pass")
	}
	if serverSalts.check(gotSalt) {
		t.Fatal("second use of the same salt must fail")
	}
}
