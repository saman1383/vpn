package manage

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/saman1383/vpn/internal/app"
)

// certDir is where auto-generated self-signed certificates live.
const certDir = app.ConfigDir + "/certs"

// certDirForWrite picks the directory new certificates are written to. The
// system location (certDir) wins whenever it can actually be written —
// production runs as root, so that is always the path there. When the process
// lacks the permission (tests, a dev run as a non-root user against an
// installed root-owned /etc/samantun), fall back to a per-user cache directory
// instead of failing the whole operation.
//
// MkdirAll alone is not enough of a test: it reports success for a directory
// that already exists even when the process cannot write into it, so a
// root-owned certs/ directory sent non-root runs straight to an open() they
// could not perform. A probe file answers the question that actually matters.
func certDirForWrite() (string, error) {
	mkdirErr := os.MkdirAll(certDir, 0755)
	if mkdirErr == nil && dirWritable(certDir) {
		return certDir, nil
	}
	if base, cerr := os.UserCacheDir(); cerr == nil {
		fallback := filepath.Join(base, "samantun", "certs")
		if ferr := os.MkdirAll(fallback, 0755); ferr == nil {
			return fallback, nil
		}
	}
	if mkdirErr == nil {
		mkdirErr = fmt.Errorf("cannot write to %s", certDir)
	}
	return "", mkdirErr
}

// dirWritable reports whether a process can create files in dir.
func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

// EnsureSelfSignedCert generates (or reuses) a self-signed certificate/key pair
// for a tunnel, used by the wss/wssmux transports. host may be a domain or IP
// to embed as a SAN; it is optional because tunnel clients skip verification
// (InsecureSkipVerify) — encryption works regardless of the name on the cert.
// It returns the on-disk cert and key paths.
func EnsureSelfSignedCert(name, host string) (certPath, keyPath string, err error) {
	// Reuse a pair that already exists in the system location before deciding
	// where to write, so a non-root run still picks up certs root generated.
	if fileExists(certDir+"/"+name+".crt") && fileExists(certDir+"/"+name+".key") {
		return certDir + "/" + name + ".crt", certDir + "/" + name + ".key", nil
	}
	dir, err := certDirForWrite()
	if err != nil {
		return "", "", err
	}
	certPath = dir + "/" + name + ".crt"
	keyPath = dir + "/" + name + ".key"
	if fileExists(certPath) && fileExists(keyPath) {
		return certPath, keyPath, nil
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", err
	}

	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "samantun", Organization: []string{"samantun"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if host != "" {
		if ip := net.ParseIP(host); ip != nil {
			tmpl.IPAddresses = []net.IP{ip}
		} else {
			tmpl.DNSNames = []string{host}
		}
	}

	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err = os.WriteFile(certPath, certPEM, 0644); err != nil {
		return "", "", err
	}
	if err = os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		return "", "", err
	}
	return certPath, keyPath, nil
}

// validCertPair checks that both TLS files exist and are readable.
func validCertPair(cert, key string) error {
	for _, f := range []string{cert, key} {
		if f == "" {
			return fmt.Errorf("both tls_cert and tls_key paths are required")
		}
		if !fileExists(f) {
			return fmt.Errorf("file not found: %s", f)
		}
	}
	return nil
}

// CertExpiry reads a PEM certificate and returns its NotAfter time. It is the
// one place certificate files are parsed, shared by the health screen and the
// web panel so the two can never disagree about the same file.
func CertExpiry(path string) (time.Time, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return time.Time{}, fmt.Errorf("%s: not a valid PEM file", path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s: unparsable certificate", path)
	}
	return cert.NotAfter, nil
}
