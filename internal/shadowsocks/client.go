package shadowsocks

import (
	"context"
	"io"
	"log"
	"net"
	"strconv"

	"github.com/saman1383/vpn/config"
	"github.com/saman1383/vpn/internal/socks5"
)

// RunClient is the engine entry point for the client (Iran) role: it exposes
// a local SOCKS5 endpoint and dials the abroad SS server for every CONNECT.
func RunClient(ctx context.Context, cfg config.ShadowsocksConfig) error {
	method, err := LookupMethod(cfg.Method)
	if err != nil {
		return err
	}
	psk, err := ParseKey(method, cfg.Password)
	if err != nil {
		return err
	}
	if cfg.ServerAddr == "" || cfg.ServerPort == 0 || cfg.SocksPort == 0 {
		return errorsNew("client needs server_addr, server_port and socks_port")
	}
	bind := cfg.SocksBind
	if bind == "" {
		bind = "127.0.0.1"
	}
	server := net.JoinHostPort(cfg.ServerAddr, strconv.Itoa(cfg.ServerPort))

	srv, err := socks5.NewServer(bind, cfg.SocksPort, ClientHandler(method, psk, server))
	if err != nil {
		return err
	}
	defer srv.Close()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	log.Printf("shadowsocks client: socks5 on %s:%d -> %s", bind, cfg.SocksPort, server)
	return srv.Serve()
}

// ClientHandler builds the SOCKS5 handler RunClient serves: every CONNECT
// opens a fresh SIP022 session to the abroad server. Exported so tests
// exercise the exact production path.
func ClientHandler(method *Method, psk []byte, server string) socks5.HandleFunc {
	return func(client net.Conn, target string) error {
		host, portStr, err := net.SplitHostPort(target)
		if err != nil {
			return err
		}
		port64, err := strconv.ParseUint(portStr, 10, 16)
		if err != nil {
			return err
		}
		up, err := net.Dial("tcp", server)
		if err != nil {
			return err
		}
		defer up.Close()
		sw, salt, err := clientRequest(up, method, psk, host, uint16(port64), nil)
		if err != nil {
			return err
		}
		sr, err := readServerResponse(up, method, psk, salt)
		if err != nil {
			return err
		}
		relay(client, sw, sr, up)
		return nil
	}
}

// relay shuttles bytes in both directions until either side fails: client →
// SW (chunked) and SR → client, closing the raw tunnel underneath so the
// sibling goroutine unblocks.
func relay(client net.Conn, sw *streamWriter, sr *streamReader, up net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(sw, client)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, sr)
		done <- struct{}{}
	}()
	<-done
	_ = up.Close()
	<-done
}
