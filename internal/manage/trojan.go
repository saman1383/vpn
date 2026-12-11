package manage

// Trojan tunnels follow the same manage pattern as Shadowsocks: a separate
// engine with its own [trojan] section and two roles — the abroad server
// terminating TLS and the Iran client exposing a local SOCKS5. The password
// is a shared plaintext chosen by the user (the wire only ever carries its
// SHA-224); the server's certificate is generated once per tunnel through
// the same self-signed helper the wss transports use, unless the form
// supplies its own cert/key pair.

import (
	"fmt"
	"strings"

	"github.com/saman1383/vpn/internal/app"
)

// CreateTrojanServer starts a Trojan server (abroad exit). certFile/keyFile
// may be empty — a self-signed pair named after the tunnel is generated
// (with sni embedded as a SAN when given).
func CreateTrojanServer(name string, listenPort int, password, sni, certFile, keyFile string) error {
	name = strings.TrimSpace(name)
	if !validName(name) {
		return fmt.Errorf("invalid tunnel name %q — use letters, digits, dots, dashes (max 40)", name)
	}
	if _, ok := Find(name); ok {
		return fmt.Errorf("a tunnel named %q already exists", name)
	}
	password = strings.TrimSpace(password)
	if password == "" {
		return fmt.Errorf("the password is required")
	}
	if err := validateTrojanPort(listenPort, "listen"); err != nil {
		return err
	}
	certFile = strings.TrimSpace(certFile)
	keyFile = strings.TrimSpace(keyFile)
	if certFile == "" || keyFile == "" {
		var err error
		certFile, keyFile, err = EnsureSelfSignedCert(name, strings.TrimSpace(sni))
		if err != nil {
			return err
		}
	} else if err := validCertPair(certFile, keyFile); err != nil {
		return err
	}
	toml := trojanRender(name, TrojanEdit{
		Role:       "server",
		ListenPort: listenPort,
		Password:   password,
		CertFile:   certFile,
		KeyFile:    keyFile,
	})
	_, err := saveGeneratedTunnel(name, toml)
	return err
}

// CreateTrojanClient starts a Trojan client (Iran entry): a local SOCKS5
// that dials the abroad server over TLS with SNI = host. The password must
// match the server's.
func CreateTrojanClient(name, host string, serverPort int, password, socksBind string, socksPort int) error {
	name = strings.TrimSpace(name)
	if !validName(name) {
		return fmt.Errorf("invalid tunnel name %q — use letters, digits, dots, dashes (max 40)", name)
	}
	if _, ok := Find(name); ok {
		return fmt.Errorf("a tunnel named %q already exists", name)
	}
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("the server IP or domain is required")
	}
	if err := validateTrojanPort(serverPort, "server"); err != nil {
		return err
	}
	password = strings.TrimSpace(password)
	if password == "" {
		return fmt.Errorf("the password is required")
	}
	if err := validateTrojanSocksPort(socksPort); err != nil {
		return err
	}
	toml := trojanRender(name, TrojanEdit{
		Role:       "client",
		ServerAddr: strings.TrimSpace(host),
		ServerPort: serverPort,
		Password:   password,
		SocksBind:  trojanBind(socksBind),
		SocksPort:  socksPort,
	})
	_, err := saveGeneratedTunnel(name, toml)
	return err
}

// TrojanEdit is a Trojan tunnel's editable config for the panel's form.
type TrojanEdit struct {
	Role       string `json:"role"`
	ListenPort int    `json:"listenPort"`
	Password   string `json:"password"`
	CertFile   string `json:"certFile"`
	KeyFile    string `json:"keyFile"`
	ServerAddr string `json:"serverAddr"`
	ServerPort int    `json:"serverPort"`
	SocksBind  string `json:"socksBind"`
	SocksPort  int    `json:"socksPort"`
}

// TrojanForEdit loads a Trojan tunnel's config so the panel can prefill its
// form. The password comes back too — it is the shared secret the other end
// needs.
func TrojanForEdit(name string) (TrojanEdit, error) {
	cfg, err := LoadTunnelConfig(name)
	if err != nil {
		return TrojanEdit{}, err
	}
	t := cfg.Trojan
	if t.Role == "" {
		return TrojanEdit{}, fmt.Errorf("%q is not a Trojan tunnel", name)
	}
	return TrojanEdit{
		Role:       t.Role,
		ListenPort: t.ListenPort,
		Password:   t.Password,
		CertFile:   t.CertFile,
		KeyFile:    t.KeyFile,
		ServerAddr: t.ServerAddr,
		ServerPort: t.ServerPort,
		SocksBind:  t.SocksBind,
		SocksPort:  t.SocksPort,
	}, nil
}

// UpdateTrojan overwrites an existing Trojan tunnel and restarts it. An
// empty password keeps the current one; a server edit without cert paths
// keeps the stored pair.
func UpdateTrojan(name string, e TrojanEdit) error {
	name = strings.TrimSpace(name)
	if !fileExists(app.ConfigPath(name)) {
		return fmt.Errorf("no tunnel named %q to edit", name)
	}
	if e.Role != "server" && e.Role != "client" {
		return fmt.Errorf("unknown role %q", e.Role)
	}
	e.Password = strings.TrimSpace(e.Password)
	e.CertFile = strings.TrimSpace(e.CertFile)
	e.KeyFile = strings.TrimSpace(e.KeyFile)
	if cfg, err := LoadTunnelConfig(name); err == nil {
		if e.Password == "" {
			e.Password = cfg.Trojan.Password
		}
		if e.Role == "server" {
			if e.CertFile == "" {
				e.CertFile = cfg.Trojan.CertFile
			}
			if e.KeyFile == "" {
				e.KeyFile = cfg.Trojan.KeyFile
			}
		}
	}
	if e.Password == "" {
		return fmt.Errorf("the password is required")
	}
	switch e.Role {
	case "server":
		if err := validateTrojanPort(e.ListenPort, "listen"); err != nil {
			return err
		}
		if e.CertFile == "" || e.KeyFile == "" {
			var err error
			e.CertFile, e.KeyFile, err = EnsureSelfSignedCert(name, e.ServerAddr)
			if err != nil {
				return err
			}
		} else if err := validCertPair(e.CertFile, e.KeyFile); err != nil {
			return err
		}
	case "client":
		if strings.TrimSpace(e.ServerAddr) == "" {
			return fmt.Errorf("the server IP or domain is required")
		}
		if err := validateTrojanPort(e.ServerPort, "server"); err != nil {
			return err
		}
		if err := validateTrojanSocksPort(e.SocksPort); err != nil {
			return err
		}
		e.ServerAddr = strings.TrimSpace(e.ServerAddr)
		e.SocksBind = trojanBind(e.SocksBind)
	}
	toml := trojanRender(name, e)
	_, err := saveGeneratedTunnel(name, toml)
	return err
}

func validateTrojanPort(port int, what string) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid %s port %d", what, port)
	}
	return nil
}

func validateTrojanSocksPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid SOCKS5 port %d", port)
	}
	return nil
}

func trojanBind(b string) string {
	b = strings.TrimSpace(b)
	if b == "" {
		return "127.0.0.1"
	}
	return b
}

// trojanRender writes the TOML for one Trojan tunnel, emitting only the
// active role's fields.
func trojanRender(name string, e TrojanEdit) string {
	var b strings.Builder
	b.WriteString("# Generated by samantun — do not edit while the service is running.\n")
	fmt.Fprintf(&b, "# name = %q\n\n", name)
	b.WriteString("[trojan]\n")
	fmt.Fprintf(&b, "role = %q\n", e.Role)
	fmt.Fprintf(&b, "password = %q\n", e.Password)
	if e.Role == "server" {
		b.WriteString("listen_addr = \"0.0.0.0\"\n")
		fmt.Fprintf(&b, "listen_port = %d\n", e.ListenPort)
		fmt.Fprintf(&b, "cert_file = %q\n", e.CertFile)
		fmt.Fprintf(&b, "key_file = %q\n", e.KeyFile)
	} else {
		fmt.Fprintf(&b, "server_addr = %q\n", e.ServerAddr)
		fmt.Fprintf(&b, "server_port = %d\n", e.ServerPort)
		fmt.Fprintf(&b, "socks_bind = %q\n", trojanBind(e.SocksBind))
		fmt.Fprintf(&b, "socks_port = %d\n", e.SocksPort)
	}
	return b.String()
}
