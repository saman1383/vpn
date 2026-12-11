package shadowsocks

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"strconv"

	"github.com/saman1383/vpn/config"
)

func errorsNew(msg string) error { return errors.New("shadowsocks: " + msg) }

// RunServer is the engine entry point for the server (abroad) role: it
// accepts SS connections, validates the SIP022 header, and relays to the
// requested destination.
func RunServer(ctx context.Context, cfg config.ShadowsocksConfig) error {
	method, err := LookupMethod(cfg.Method)
	if err != nil {
		return err
	}
	psk, err := ParseKey(method, cfg.Password)
	if err != nil {
		return err
	}
	if cfg.ListenPort == 0 {
		return errorsNew("server needs listen_port")
	}
	bind := cfg.ListenAddr
	if bind == "" {
		bind = "0.0.0.0"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(cfg.ListenPort)))
	if err != nil {
		return err
	}
	defer ln.Close()
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	log.Printf("shadowsocks server: listening on %s", ln.Addr())
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			log.Printf("shadowsocks server: accept: %v", err)
			continue
		}
		go handleServerConn(conn, method, psk)
	}
}

func handleServerConn(conn net.Conn, method *Method, psk []byte) {
	defer conn.Close()
	host, port, salt, sr, early, err := serverRequest(conn, method, psk)
	if err != nil {
		log.Printf("shadowsocks server: handshake from %s: %v", conn.RemoteAddr(), err)
		return
	}
	sw, err := serverResponse(conn, method, psk, salt)
	if err != nil {
		return
	}
	target, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		return
	}
	defer target.Close()
	if len(early) > 0 {
		if _, err := target.Write(early); err != nil {
			return
		}
	}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(target, sr)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(sw, target)
		done <- struct{}{}
	}()
	<-done
	_ = conn.Close()
	<-done
}
