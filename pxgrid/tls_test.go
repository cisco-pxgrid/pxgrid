package pxgrid

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/youmark/pkcs8"
)

type keyFixture struct {
	dir      string
	certFile string
	key      any
}

func newKeyFixture(t *testing.T) keyFixture {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "pxgrid-client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	f := keyFixture{dir: dir, certFile: filepath.Join(dir, "cert.pem"), key: key}
	writePEM(t, f.certFile, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	return f
}

func writePEM(t *testing.T, path string, blocks ...*pem.Block) {
	t.Helper()
	var data []byte
	for _, b := range blocks {
		data = append(data, pem.EncodeToMemory(b)...)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNewTLSConfigKeyFormats(t *testing.T) {
	f := newKeyFixture(t)
	ec := f.key.(*ecdsa.PrivateKey)
	pk8, _ := x509.MarshalPKCS8PrivateKey(ec)
	sec1, _ := x509.MarshalECPrivateKey(ec)
	enc, err := pkcs8.MarshalPrivateKey(ec, []byte("s3cret"), nil)
	if err != nil {
		t.Fatal(err)
	}

	for name, block := range map[string]*pem.Block{
		"pkcs8":           {Type: "PRIVATE KEY", Bytes: pk8},
		"sec1":            {Type: "EC PRIVATE KEY", Bytes: sec1},
		"encrypted pkcs8": {Type: "ENCRYPTED PRIVATE KEY", Bytes: enc},
	} {
		t.Run(name, func(t *testing.T) {
			keyFile := filepath.Join(f.dir, strings.ReplaceAll(name, " ", "_")+".key")
			writePEM(t, keyFile, block)
			cfg, err := NewTLSConfig(TLSOptions{CertFile: f.certFile, KeyFile: keyFile, KeyPassword: "s3cret"})
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.Certificates) != 1 || cfg.InsecureSkipVerify {
				t.Errorf("unexpected config: %+v", cfg)
			}
		})
	}

	t.Run("key in cert file", func(t *testing.T) {
		certPEM, _ := os.ReadFile(f.certFile)
		combined := filepath.Join(f.dir, "combined.pem")
		data := append(certPEM, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk8})...)
		if err := os.WriteFile(combined, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewTLSConfig(TLSOptions{CertFile: combined}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestNewTLSConfigRSA(t *testing.T) {
	f := newKeyFixture(t)
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(f.dir, "rsa.key")
	writePEM(t, keyFile, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rk)})
	// The RSA key parses but does not match the EC certificate.
	_, err = NewTLSConfig(TLSOptions{CertFile: f.certFile, KeyFile: keyFile})
	if err == nil || !strings.Contains(err.Error(), "certificate/key") {
		t.Errorf("mismatched key: err = %v", err)
	}
}

func TestNewTLSConfigErrors(t *testing.T) {
	f := newKeyFixture(t)
	ec := f.key.(*ecdsa.PrivateKey)
	enc, _ := pkcs8.MarshalPrivateKey(ec, []byte("right"), nil)
	encFile := filepath.Join(f.dir, "enc.key")
	writePEM(t, encFile, &pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: enc})
	legacyFile := filepath.Join(f.dir, "legacy.key")
	writePEM(t, legacyFile, &pem.Block{Type: "RSA PRIVATE KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-128-CBC,00"}, Bytes: []byte{1}})
	garbage := filepath.Join(f.dir, "garbage.pem")
	if err := os.WriteFile(garbage, []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := map[string]struct {
		opts TLSOptions
		want string
	}{
		"insecure with CA":  {TLSOptions{Insecure: true, CAFile: f.certFile}, "mutually exclusive"},
		"missing CA":        {TLSOptions{CAFile: filepath.Join(f.dir, "nope")}, "reading CA"},
		"CA no certs":       {TLSOptions{CAFile: garbage}, "no certificates"},
		"key without cert":  {TLSOptions{KeyFile: encFile}, "without client certificate"},
		"missing cert":      {TLSOptions{CertFile: filepath.Join(f.dir, "nope")}, "reading client certificate"},
		"missing key":       {TLSOptions{CertFile: f.certFile, KeyFile: filepath.Join(f.dir, "nope")}, "reading client key"},
		"no key in file":    {TLSOptions{CertFile: f.certFile}, "no private key"},
		"encrypted no pass": {TLSOptions{CertFile: f.certFile, KeyFile: encFile}, "password is required"},
		"wrong password":    {TLSOptions{CertFile: f.certFile, KeyFile: encFile, KeyPassword: "wrong"}, "wrong password"},
		"legacy encrypted":  {TLSOptions{CertFile: f.certFile, KeyFile: legacyFile}, "legacy"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := NewTLSConfig(tt.opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestNewTLSConfigCAAndInsecure(t *testing.T) {
	f := newKeyFixture(t)
	cfg, err := NewTLSConfig(TLSOptions{CAFile: f.certFile})
	if err != nil || cfg.RootCAs == nil {
		t.Fatalf("CA: %+v, %v", cfg, err)
	}
	cfg, err = NewTLSConfig(TLSOptions{Insecure: true})
	if err != nil || !cfg.InsecureSkipVerify {
		t.Fatalf("insecure: %+v, %v", cfg, err)
	}
}

func TestValidateFilter(t *testing.T) {
	if err := ValidateFilter("sessions[?state == 'STARTED']"); err != nil {
		t.Errorf("valid filter rejected: %v", err)
	}
	if err := ValidateFilter("sessions[?"); err == nil || !strings.Contains(err.Error(), "invalid JMESPath") {
		t.Errorf("invalid filter: err = %v", err)
	}
}
