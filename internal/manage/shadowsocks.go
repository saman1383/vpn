package manage

// Shadowsocks tunnels are created like WireGuard/Packet ones: a separate
// engine with its own [shadowsocks] section. Two roles — a server that is
// the abroad exit, and a client that is the Iran entry exposing a local
// SOCKS5. The cipher is always one of the SIP022 "2022-blake3-*" methods and
// the password is a base64 PSK that must be identical on both ends; when the
// server form leaves it empty a fresh key is generated and shown in the edit
// form.

import (
	"fmt"
	"strings"

	"github.com/saman1383/vpn/internal/app"
	"github.com/saman1383/vpn/internal/shadowsocks"
)

// CreateSSServer starts a Shadowsocks2022 server (abroad exit). An empty
// password generates a fresh base64 key for the method. It returns the
// effective password — generated or supplied — so the panel can show it once
// for copying into the client.
func CreateSSServer(name string, listenPort int, method, password string) (string, error) {
	name = strings.TrimSpace(name)
	if !validName(name) {
		return "", fmt.Errorf("invalid tunnel name %q — use letters, digits, dots, dashes (max 40)", name)
	}
	if _, ok := Find(name); ok {
		return "", fmt.Errorf("a tunnel named %q already exists", name)
	}
	m, err := shadowsocks.LookupMethod(method)
	if err != nil {
		return "", err
	}
	password = strings.TrimSpace(password)
	if password == "" {
		password, err = shadowsocks.GenerateKey(m)
		if err != nil {
			return "", err
		}
	} else if _, err := shadowsocks.ParseKey(m, password); err != nil {
		return "", err
	}
	if err := validateSSPort(listenPort, "listen"); err != nil {
		return "", err
	}
	toml := ssRender(name, SSEdit{
		Role:       "server",
		ListenPort: listenPort,
		Method:     m.Name,
		Password:   password,
	})
	if _, err := saveGeneratedTunnel(name, toml); err != nil {
		return "", err
	}
	return password, nil
}

// CreateSSClient starts a Shadowsocks2022 client (Iran entry): a local
// SOCKS5 that dials the abroad server. The password must match the server's.
func CreateSSClient(name, host string, serverPort int, method, password, socksBind string, socksPort int) error {
	name = strings.TrimSpace(name)
	if !validName(name) {
		return fmt.Errorf("invalid tunnel name %q — use letters, digits, dots, dashes (max 40)", name)
	}
	if _, ok := Find(name); ok {
		return fmt.Errorf("a tunnel named %q already exists", name)
	}
	m, err := shadowsocks.LookupMethod(method)
	if err != nil {
		return err
	}
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("the server IP or domain is required")
	}
	if err := validateSSPort(serverPort, "server"); err != nil {
		return err
	}
	password = strings.TrimSpace(password)
	if password == "" {
		return fmt.Errorf("the password (base64 key) is required")
	}
	if _, err := shadowsocks.ParseKey(m, password); err != nil {
		return err
	}
	if err := validateSSSocksPort(socksPort); err != nil {
		return err
	}
	toml := ssRender(name, SSEdit{
		Role:       "client",
		ServerAddr: strings.TrimSpace(host),
		ServerPort: serverPort,
		Method:     m.Name,
		Password:   password,
		SocksBind:  ssBind(socksBind),
		SocksPort:  socksPort,
	})
	_, err = saveGeneratedTunnel(name, toml)
	return err
}

// SSEdit is a Shadowsocks tunnel's editable config for the panel's form. The
// form posts only the fields its current role shows; empty strings mean
// "keep the stored value" where noted.
type SSEdit struct {
	Role       string `json:"role"`
	ListenPort int    `json:"listenPort"`
	ServerAddr string `json:"serverAddr"`
	ServerPort int    `json:"serverPort"`
	Method     string `json:"method"`
	Password   string `json:"password"`
	SocksBind  string `json:"socksBind"`
	SocksPort  int    `json:"socksPort"`
}

// SSForEdit loads a Shadowsocks tunnel's config so the panel can prefill its
// form. The password comes back too — it is the shared key the other end
// needs.
func SSForEdit(name string) (SSEdit, error) {
	cfg, err := LoadTunnelConfig(name)
	if err != nil {
		return SSEdit{}, err
	}
	s := cfg.Shadowsocks
	if s.Role == "" {
		return SSEdit{}, fmt.Errorf("%q is not a Shadowsocks tunnel", name)
	}
	return SSEdit{
		Role:       s.Role,
		ListenPort: s.ListenPort,
		ServerAddr: s.ServerAddr,
		ServerPort: s.ServerPort,
		Method:     s.Method,
		Password:   s.Password,
		SocksBind:  s.SocksBind,
		SocksPort:  s.SocksPort,
	}, nil
}

// UpdateSS overwrites an existing Shadowsocks tunnel and restarts it. An
// empty password keeps the current key, so editing ports does not require
// re-pasting it.
func UpdateSS(name string, e SSEdit) error {
	name = strings.TrimSpace(name)
	if !fileExists(app.ConfigPath(name)) {
		return fmt.Errorf("no tunnel named %q to edit", name)
	}
	if e.Role != "server" && e.Role != "client" {
		return fmt.Errorf("unknown role %q", e.Role)
	}
	m, err := shadowsocks.LookupMethod(e.Method)
	if err != nil {
		return err
	}
	e.Password = strings.TrimSpace(e.Password)
	if e.Password == "" {
		if cfg, err := LoadTunnelConfig(name); err == nil {
			e.Password = cfg.Shadowsocks.Password
		}
	}
	if _, err := shadowsocks.ParseKey(m, e.Password); err != nil {
		return err
	}
	e.Method = m.Name
	switch e.Role {
	case "server":
		if err := validateSSPort(e.ListenPort, "listen"); err != nil {
			return err
		}
	case "client":
		if strings.TrimSpace(e.ServerAddr) == "" {
			return fmt.Errorf("the server IP or domain is required")
		}
		if err := validateSSPort(e.ServerPort, "server"); err != nil {
			return err
		}
		if err := validateSSSocksPort(e.SocksPort); err != nil {
			return err
		}
		e.ServerAddr = strings.TrimSpace(e.ServerAddr)
		e.SocksBind = ssBind(e.SocksBind)
	}
	toml := ssRender(name, e)
	_, err = saveGeneratedTunnel(name, toml)
	return err
}

func validateSSPort(port int, what string) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid %s port %d", what, port)
	}
	return nil
}

func validateSSSocksPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid SOCKS5 port %d", port)
	}
	return nil
}

func ssBind(b string) string {
	b = strings.TrimSpace(b)
	if b == "" {
		return "127.0.0.1"
	}
	return b
}

// ssRender writes the TOML for one Shadowsocks tunnel. Only the fields the
// active role uses are emitted, so a role switch on edit drops the other
// side's leftovers instead of leaving a half-valid section behind.
func ssRender(name string, e SSEdit) string {
	var b strings.Builder
	b.WriteString("# Generated by samantun — do not edit while the service is running.\n")
	fmt.Fprintf(&b, "# name = %q\n\n", name)
	b.WriteString("[shadowsocks]\n")
	fmt.Fprintf(&b, "role = %q\n", e.Role)
	fmt.Fprintf(&b, "method = %q\n", e.Method)
	fmt.Fprintf(&b, "password = %q\n", e.Password)
	if e.Role == "server" {
		b.WriteString("listen_addr = \"0.0.0.0\"\n")
		fmt.Fprintf(&b, "listen_port = %d\n", e.ListenPort)
	} else {
		fmt.Fprintf(&b, "server_addr = %q\n", e.ServerAddr)
		fmt.Fprintf(&b, "server_port = %d\n", e.ServerPort)
		fmt.Fprintf(&b, "socks_bind = %q\n", ssBind(e.SocksBind))
		fmt.Fprintf(&b, "socks_port = %d\n", e.SocksPort)
	}
	return b.String()
}
