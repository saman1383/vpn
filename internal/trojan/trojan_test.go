package trojan

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/saman1383/vpn/config"
	"github.com/saman1383/vpn/internal/socks5"
)

func TestPasswordHash(t *testing.T) {
	h := passwordHash("hunter2")
	if len(h) != 56 {
		t.Fatalf("hash length = %d, want 56", len(h))
	}
	for _, c := range h {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("hash %q is not lowercase hex", h)
		}
	}
	if h != passwordHash("hunter2") {
		t.Fatal("hash must be deterministic")
	}
	if h == passwordHash("hunter3") {
		t.Fatal("different passwords must hash differently")
	}
	if !hashEqual(h, passwordHash("hunter2")) {
		t.Fatal("hashEqual must accept the matching hash")
	}
	if hashEqual(h, passwordHash("hunter3")) {
		t.Fatal("hashEqual must reject a different hash")
	}
	if hashEqual(h, h[:55]) {
		t.Fatal("hashEqual must reject length mismatches")
	}
}

// genCert writes a self-signed localhost certificate pair into a temp dir.
func genCert(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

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

// startTrojanServer runs the production server handler behind real TLS on an
// ephemeral port.
func startTrojanServer(t *testing.T, password, certFile, keyFile string) (addr string, stop func()) {
	t.Helper()
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := passwordHash(password)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleServerConn(c, want)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close(); <-done }
}

// socks5Connect performs a SOCKS5 CONNECT handshake against addr for target.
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
	const password = "correct horse battery staple"
	certFile, keyFile := genCert(t)

	echoAddr, stopEcho := startEcho(t)
	defer stopEcho()
	tjAddr, stopTJ := startTrojanServer(t, password, certFile, keyFile)
	defer stopTJ()

	host, portStr, _ := net.SplitHostPort(tjAddr)
	var port uint16
	for _, ch := range portStr {
		port = port*10 + uint16(ch-'0')
	}
	cfg := config.TrojanConfig{
		Role:       "client",
		Password:   password,
		ServerAddr: host,
		ServerPort: int(port),
		SocksBind:  "127.0.0.1",
		SocksPort:  0,
	}

	srv, err := socks5.NewServer("127.0.0.1", 0, ClientHandler(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() { _ = srv.Serve() }()

	conn := socks5Connect(t, srv.Addr().String(), echoAddr)
	defer conn.Close()

	if _, err := conn.Write([]byte("hello trojan")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("hello trojan"))
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("small echo: %v", err)
	}
	if string(buf) != "hello trojan" {
		t.Fatalf("small echo = %q", buf)
	}

	big := make([]byte, 200_000)
	for i := range big {
		big[i] = byte(i)
	}
	go func() {
		_, _ = conn.Write(big)
	}()
	got := make([]byte, len(big))
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("big echo: %v", err)
	}
	for i := range big {
		if big[i] != got[i] {
			t.Fatalf("big echo mismatch at %d", i)
		}
	}
}

// TestWrongPasswordRejected ensures a bad hash makes the server hang up
// without relaying anything.
func TestWrongPasswordRejected(t *testing.T) {
	certFile, keyFile := genCert(t)
	tjAddr, stopTJ := startTrojanServer(t, "right-password", certFile, keyFile)
	defer stopTJ()

	raw, err := tls.Dial("tcp", tjAddr, &tls.Config{InsecureSkipVerify: true, ServerName: "localhost"})
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	bad := make([]byte, 56)
	for i := range bad {
		bad[i] = 'a'
	}
	if _, err := raw.Write(append(bad, crlf...)); err != nil {
		t.Fatal(err)
	}
	_ = raw.SetReadDeadline(time.Now().Add(3 * time.Second))
	one := make([]byte, 1)
	if _, err := raw.Read(one); err == nil {
		t.Fatal("server must hang up on a wrong password")
	}
}
