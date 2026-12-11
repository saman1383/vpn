package trojan

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/saman1383/vpn/config"
	"github.com/saman1383/vpn/internal/socks5"
)

// RunServer is the engine entry point for the server (abroad) role: a TLS
// listener that validates the Trojan header and relays to the destination.
func RunServer(ctx context.Context, cfg config.TrojanConfig) error {
	if cfg.ListenPort == 0 {
		return errors.New("trojan: server needs listen_port")
	}
	if splitPassword(cfg.Password) == "" {
		return errors.New("trojan: server needs password")
	}
	if cfg.CertFile == "" || cfg.KeyFile == "" {
		return errors.New("trojan: server needs cert_file and key_file")
	}
	cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return err
	}
	bind := cfg.ListenAddr
	if bind == "" {
		bind = "0.0.0.0"
	}
	ln, err := tls.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(cfg.ListenPort)), &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		return err
	}
	defer ln.Close()
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	log.Printf("trojan server: listening on %s", ln.Addr())
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			log.Printf("trojan server: accept: %v", err)
			continue
		}
		go handleServerConn(conn, passwordHash(splitPassword(cfg.Password)))
	}
}

func handleServerConn(conn net.Conn, wantHash string) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(headerReadTimeout))

	// [56-byte hex SHA-224][CRLF]
	auth := make([]byte, 56)
	if _, err := io.ReadFull(conn, auth); err != nil {
		return
	}
	if !hashEqual(string(auth), wantHash) {
		// Wrong password: hang up without a distinguishable reply.
		return
	}
	term := make([]byte, 2)
	if _, err := io.ReadFull(conn, term); err != nil || !isCRLF(term) {
		return
	}

	// [CMD][ATYP+ADDR+PORT][CRLF]
	cmd := make([]byte, 1)
	if _, err := io.ReadFull(conn, cmd); err != nil {
		return
	}
	if cmd[0] != commandConnect {
		return
	}
	host, port, _, err := socks5.ReadAddr(conn)
	if err != nil {
		return
	}
	if _, err := io.ReadFull(conn, term); err != nil || !isCRLF(term) {
		return
	}
	_ = conn.SetDeadline(time.Time{})

	target, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		return
	}
	defer target.Close()
	relay(conn, target)
}

// relay shuttles bytes both ways until either side fails, then closes both.
func relay(a, b net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(a, b)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(b, a)
		done <- struct{}{}
	}()
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}
