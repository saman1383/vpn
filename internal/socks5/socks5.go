// Package socks5 implements the minimal SOCKS5 server half that the panel's
// direct-type tunnels (Shadowsocks2022, Trojan) expose on localhost for
// X-UI/Xray to point their outbound at: no authentication, CONNECT only, TCP
// only. It also exports the SOCKS5 address encoding — ATYP + ADDR + PORT —
// because both tunnel protocols carry exactly that byte sequence inside
// their own request headers.
package socks5

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
)

// ErrUnsupportedCommand is returned when a client asks for anything other
// than CONNECT (UDP ASSOCIATE and BIND are not served).
var ErrUnsupportedCommand = errors.New("socks5: unsupported command")

// HandleFunc is invoked after a successful SOCKS5 negotiation with the
// connected client and the requested target ("host:port"). The callback owns
// the client connection from then on — it must close it.
type HandleFunc func(client net.Conn, target string) error

// Server is a SOCKS5 listener.
type Server struct {
	ln     net.Listener
	handle HandleFunc
}

// NewServer binds bind:port and serves every accepted connection through
// handle.
func NewServer(bind string, port int, handle HandleFunc) (*Server, error) {
	if handle == nil {
		return nil, errors.New("socks5: missing handler")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(bind, fmt.Sprint(port)))
	if err != nil {
		return nil, err
	}
	return &Server{ln: ln, handle: handle}, nil
}

// Close stops the listener.
func (s *Server) Close() error { return s.ln.Close() }

// Addr returns the listener address (useful with port 0 in tests).
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Serve accepts connections until the listener is closed. It returns nil on
// a clean close.
func (s *Server) Serve() error {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.serveConn(conn)
	}
}

func (s *Server) serveConn(conn net.Conn) {
	defer conn.Close()
	if err := negotiate(conn); err != nil {
		return
	}
	target, cmd, err := readRequest(conn)
	if err != nil {
		return
	}
	if cmd != cmdConnect {
		// Command not supported (0x07).
		_, _ = conn.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	// The reply is written before the handler runs so the client sees the
	// connection established even when the real dial happens underneath.
	if err := writeReply(conn, nil); err != nil {
		return
	}
	_ = s.handle(conn, target)
}

const (
	cmdConnect = 0x01
)

func negotiate(conn net.Conn) error {
	header := make([]byte, 2)
	if _, err := io.ReadFull(conn, header); err != nil {
		return err
	}
	if header[0] != 0x05 {
		return errors.New("socks5: not version 5")
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return err
	}
	// No-authentication only.
	_, err := conn.Write([]byte{0x05, 0x00})
	return err
}

func readRequest(conn net.Conn) (target string, cmd byte, err error) {
	header := make([]byte, 3)
	if _, err = io.ReadFull(conn, header); err != nil {
		return "", 0, err
	}
	if header[0] != 0x05 {
		return "", 0, errors.New("socks5: not version 5")
	}
	cmd = header[1]
	host, port, _, err := ReadAddr(conn)
	if err != nil {
		return "", 0, err
	}
	return net.JoinHostPort(host, fmt.Sprint(port)), cmd, nil
}

func writeReply(conn net.Conn, _ net.Addr) error {
	// Bound address: IPv4 0.0.0.0:0 — the client rarely looks at it.
	_, err := conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	return err
}

// ReadAddr parses a SOCKS5 address (ATYP + ADDR + PORT) from r and returns
// the host, the port, and how many bytes were consumed. It is the shared
// parser for the SOCKS5 handshake and for the Shadowsocks/Trojan request
// headers, which use the same encoding.
func ReadAddr(r io.Reader) (host string, port uint16, n int, err error) {
	atyp := make([]byte, 1)
	if _, err = io.ReadFull(r, atyp); err != nil {
		return "", 0, 0, err
	}
	n = 1
	switch atyp[0] {
	case 0x01:
		ip := make([]byte, 4)
		if _, err = io.ReadFull(r, ip); err != nil {
			return "", 0, 0, err
		}
		host = net.IP(ip).String()
		n += 4
	case 0x04:
		ip := make([]byte, 16)
		if _, err = io.ReadFull(r, ip); err != nil {
			return "", 0, 0, err
		}
		host = net.IP(ip).String()
		n += 16
	case 0x03:
		lenBuf := make([]byte, 1)
		if _, err = io.ReadFull(r, lenBuf); err != nil {
			return "", 0, 0, err
		}
		n++
		name := make([]byte, int(lenBuf[0]))
		if _, err = io.ReadFull(r, name); err != nil {
			return "", 0, 0, err
		}
		host = string(name)
		n += len(name)
	default:
		return "", 0, 0, fmt.Errorf("socks5: unknown address type %d", atyp[0])
	}
	portBuf := make([]byte, 2)
	if _, err = io.ReadFull(r, portBuf); err != nil {
		return "", 0, 0, err
	}
	n += 2
	return host, binary.BigEndian.Uint16(portBuf), n, nil
}

// AddrLen returns the encoded length of host in the SOCKS5 address format.
func AddrLen(host string) int {
	ip := net.ParseIP(host)
	switch {
	case ip == nil:
		return 1 + 1 + len(host) + 2
	case ip.To4() != nil:
		return 1 + 4 + 2
	default:
		return 1 + 16 + 2
	}
}

// WriteAddr appends host:port to buf in the SOCKS5 address format and
// returns the extended buffer.
func WriteAddr(buf []byte, host string, port uint16) []byte {
	ip := net.ParseIP(host)
	switch {
	case ip != nil && ip.To4() != nil:
		buf = append(buf, 0x01)
		buf = append(buf, ip.To4()...)
	case ip != nil:
		buf = append(buf, 0x04)
		buf = append(buf, ip.To16()...)
	default:
		buf = append(buf, 0x03, byte(len(host)))
		buf = append(buf, host...)
	}
	return binary.BigEndian.AppendUint16(buf, port)
}
