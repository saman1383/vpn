package trojan

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"strconv"

	"github.com/saman1383/vpn/config"
	"github.com/saman1383/vpn/internal/socks5"
)

// RunClient is the engine entry point for the client (Iran) role: it exposes
// a local SOCKS5 endpoint and opens one TLS-camouflaged Trojan session per
// CONNECT.
func RunClient(ctx context.Context, cfg config.TrojanConfig) error {
	if cfg.ServerAddr == "" || cfg.ServerPort == 0 || cfg.SocksPort == 0 {
		return errors.New("trojan: client needs server_addr, server_port and socks_port")
	}
	if splitPassword(cfg.Password) == "" {
		return errors.New("trojan: client needs password")
	}
	bind := cfg.SocksBind
	if bind == "" {
		bind = "127.0.0.1"
	}
	srv, err := socks5.NewServer(bind, cfg.SocksPort, ClientHandler(cfg))
	if err != nil {
		return err
	}
	defer srv.Close()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	log.Printf("trojan client: socks5 on %s:%d -> %s:%d", bind, cfg.SocksPort, cfg.ServerAddr, cfg.ServerPort)
	return srv.Serve()
}

// ClientHandler builds the SOCKS5 handler RunClient serves. Exported so
// tests exercise the exact production path.
func ClientHandler(cfg config.TrojanConfig) socks5.HandleFunc {
	want := passwordHash(splitPassword(cfg.Password))
	server := net.JoinHostPort(cfg.ServerAddr, strconv.Itoa(cfg.ServerPort))
	return func(client net.Conn, target string) error {
		host, portStr, err := net.SplitHostPort(target)
		if err != nil {
			return err
		}
		port64, err := strconv.ParseUint(portStr, 10, 16)
		if err != nil {
			return err
		}
		// The panel's certificates are self-signed by default, so chain
		// verification cannot succeed out of the box; the connection still
		// presents the configured SNI, which is what the camouflage needs.
		// The password (as its SHA-224) authenticates the session instead.
		dialer := &tls.Dialer{Config: &tls.Config{
			ServerName:         cfg.ServerAddr,
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS12,
		}}
		up, err := dialer.Dial("tcp", server)
		if err != nil {
			return err
		}
		defer up.Close()

		header := make([]byte, 0, 56+2+1+socks5.AddrLen(host)+2)
		header = append(header, want...)
		header = append(header, crlf...)
		header = append(header, commandConnect)
		header = socks5.WriteAddr(header, host, uint16(port64))
		header = append(header, crlf...)
		if _, err := up.Write(header); err != nil {
			return err
		}
		relay(client, up)
		return nil
	}
}
