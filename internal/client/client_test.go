package client

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wgzhao/mongo-go/internal/config"
)

func generateTestCerts(t *testing.T, dnsName string) (caPath, leafPath string, caCert, leafCert *x509.Certificate) {
	t.Helper()
	dir := t.TempDir()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err = x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caPath = filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caPath, caPEM, 0600); err != nil {
		t.Fatalf("write CA pem: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	leafCert, err = x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	combinedPEM := append(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER})...,
	)
	leafPath = filepath.Join(dir, "client.pem")
	if err := os.WriteFile(leafPath, combinedPEM, 0600); err != nil {
		t.Fatalf("write leaf pem: %v", err)
	}
	return caPath, leafPath, caCert, leafCert
}

func TestBuildClientOptionsTLSFlagPreservation(t *testing.T) {
	caPath, certKeyPath, _, leafCert := generateTestCerts(t, "other.example.com")
	_, _, _, untrustedLeaf := generateTestCerts(t, "untrusted.example.com")

	t.Run("ca_file_with_allow_invalid_certs", func(t *testing.T) {
		opts, _, err := config.Parse([]string{
			"--tlsCAFile", caPath,
			"--tlsAllowInvalidCertificates",
			"--host", "db.internal",
		})
		if err != nil {
			t.Fatalf("config.Parse: %v", err)
		}
		clientOpts, err := buildClientOptions(opts)
		if err != nil {
			t.Fatalf("buildClientOptions: %v", err)
		}
		if clientOpts.TLSConfig == nil {
			t.Fatal("expected non-nil TLSConfig")
		}
		if clientOpts.TLSConfig.RootCAs == nil {
			t.Fatal("expected RootCAs loaded from --tlsCAFile")
		}
		if !clientOpts.TLSConfig.InsecureSkipVerify {
			t.Fatal("expected InsecureSkipVerify=true when --tlsAllowInvalidCertificates is set")
		}
		if clientOpts.TLSConfig.VerifyConnection != nil {
			t.Fatal("expected VerifyConnection=nil when --tlsAllowInvalidCertificates is set")
		}
	})

	t.Run("ca_file_with_allow_invalid_hostnames", func(t *testing.T) {
		opts, _, err := config.Parse([]string{
			"--tlsCAFile", caPath,
			"--tlsAllowInvalidHostnames",
			"--host", "db.internal",
		})
		if err != nil {
			t.Fatalf("config.Parse: %v", err)
		}
		clientOpts, err := buildClientOptions(opts)
		if err != nil {
			t.Fatalf("buildClientOptions: %v", err)
		}
		if clientOpts.TLSConfig == nil || !clientOpts.TLSConfig.InsecureSkipVerify || clientOpts.TLSConfig.VerifyConnection == nil {
			t.Fatalf("expected InsecureSkipVerify=true with custom VerifyConnection, got %+v", clientOpts.TLSConfig)
		}
		// Cert signed by caPath for "other.example.com" must pass despite hostname mismatch.
		if err := clientOpts.TLSConfig.VerifyConnection(tls.ConnectionState{
			PeerCertificates: []*x509.Certificate{leafCert},
		}); err != nil {
			t.Fatalf("expected cert signed by --tlsCAFile to pass VerifyConnection, got: %v", err)
		}
		// Cert signed by a different untrusted CA must still be rejected.
		if err := clientOpts.TLSConfig.VerifyConnection(tls.ConnectionState{
			PeerCertificates: []*x509.Certificate{untrustedLeaf},
		}); err == nil {
			t.Fatal("expected untrusted cert to be rejected by VerifyConnection")
		}
	})

	t.Run("cert_key_file_preserves_uri_tls_insecure", func(t *testing.T) {
		opts, _, err := config.Parse([]string{
			"--tlsCertificateKeyFile", certKeyPath,
			"mongodb://db.internal:27017/app?tls=true&tlsInsecure=true",
		})
		if err != nil {
			t.Fatalf("config.Parse: %v", err)
		}
		clientOpts, err := buildClientOptions(opts)
		if err != nil {
			t.Fatalf("buildClientOptions: %v", err)
		}
		if clientOpts.TLSConfig == nil {
			t.Fatal("expected non-nil TLSConfig")
		}
		if len(clientOpts.TLSConfig.Certificates) != 1 {
			t.Fatalf("expected 1 client certificate, got %d", len(clientOpts.TLSConfig.Certificates))
		}
		if !clientOpts.TLSConfig.InsecureSkipVerify {
			t.Fatal("expected URI tlsInsecure=true to be preserved when --tlsCertificateKeyFile is set")
		}
	})

	t.Run("uri_tlsAllowInvalidCertificates_without_cli_files", func(t *testing.T) {
		opts, _, err := config.Parse([]string{
			"mongodb://db.internal:27017/app?tls=true&tlsAllowInvalidCertificates=true",
		})
		if err != nil {
			t.Fatalf("config.Parse: %v", err)
		}
		clientOpts, err := buildClientOptions(opts)
		if err != nil {
			t.Fatalf("buildClientOptions: %v", err)
		}
		if clientOpts.TLSConfig == nil || !clientOpts.TLSConfig.InsecureSkipVerify {
			t.Fatalf("expected InsecureSkipVerify=true from URI tlsAllowInvalidCertificates, got %+v", clientOpts.TLSConfig)
		}
	})
}

func TestBuildClientOptionsConnectURIExplicitTLSFalseOverridesBaseTLS(t *testing.T) {
	base := &config.Options{
		TLS:                      true,
		TLSCAFile:                "/tmp/base-ca-does-not-exist.pem",
		TLSCertKeyFile:           "/tmp/base-client-does-not-exist.pem",
		TLSAllowInvalidCerts:     true,
		TLSAllowInvalidHostnames: true,
	}
	for _, uri := range []string{
		"mongodb://plainhost:27017/app?tls=false",
		"mongodb://plainhost:27017/app?ssl=false",
	} {
		opts, err := config.ParseConnectURI(uri, base)
		if err != nil {
			t.Fatalf("ParseConnectURI(%q): %v", uri, err)
		}
		clientOpts, err := buildClientOptions(opts)
		if err != nil {
			t.Fatalf("buildClientOptions(%q): %v", uri, err)
		}
		if clientOpts.TLSConfig != nil {
			t.Fatalf("buildClientOptions(%q) unexpectedly enabled TLS: %+v", uri, clientOpts.TLSConfig)
		}
	}
}

func TestSessionNestedOpContextAndTimeout(t *testing.T) {
	s := &Session{timeout: 5 * time.Second}

	outerCtx, outerCancel := s.OpContext()
	defer outerCancel()

	innerCtx, innerCancel := s.OpContextWithTimeout(200 * time.Millisecond)
	// Cancelling inner must NOT clear or cancel outer.
	innerCancel()
	if innerCtx.Err() == nil {
		t.Fatal("expected innerCtx to be cancelled")
	}
	if outerCtx.Err() != nil {
		t.Fatalf("innerCancel must not cancel outerCtx: %v", outerCtx.Err())
	}

	// Ctrl+C (CancelActiveOp) must still cancel outerCtx.
	if !s.CancelActiveOp() {
		t.Fatal("expected CancelActiveOp to report active operation")
	}
	if outerCtx.Err() == nil {
		t.Fatal("expected outerCtx to be cancelled by CancelActiveOp")
	}

	outerCancel()
	if s.CancelActiveOp() {
		t.Fatal("expected no active operations after all cancels")
	}

	// Custom timeout context must also be cancellable via CancelActiveOp.
	customCtx, customCancel := s.OpContextWithTimeout(10 * time.Second)
	defer customCancel()
	if !s.CancelActiveOp() {
		t.Fatal("expected CancelActiveOp to cancel custom-timeout context")
	}
	if customCtx.Err() == nil {
		t.Fatal("expected customCtx to be cancelled by CancelActiveOp")
	}
}

func TestBuildClientOptionsResolvedPasswordFromStrippedURI(t *testing.T) {
	opts := &config.Options{
		URI:         "mongodb://alice@db.example.com:27017/app",
		ConnTimeout: 2 * time.Second,
	}
	if !opts.NeedsPassword() {
		t.Fatal("username-only URI should need a password")
	}
	opts.ApplyResolvedPassword("envSecret")
	if opts.Username != "alice" || opts.Password != "envSecret" || opts.AuthDB != "app" {
		t.Fatalf("ApplyResolvedPassword result: %+v", opts)
	}
	clientOpts, err := buildClientOptions(opts)
	if err != nil {
		t.Fatalf("buildClientOptions: %v", err)
	}
	if clientOpts.Auth == nil {
		t.Fatal("expected Auth credentials to be configured")
	}
	if clientOpts.Auth.Username != "alice" || clientOpts.Auth.Password != "envSecret" || clientOpts.Auth.AuthSource != "app" {
		t.Fatalf("unexpected Auth credential: %+v", clientOpts.Auth)
	}
}

func TestRedactConnectErrorMasksCredentials(t *testing.T) {
	got := redactConnectError(errors.New("failed using mongodb://bob:topSecret@localhost:27017/db: timeout"))
	if got == nil || strings.Contains(got.Error(), "topSecret") || !strings.Contains(got.Error(), "bob:***@") {
		t.Fatalf("redactConnectError = %v", got)
	}
}

func TestFormatConnectErrorWireVersionHint(t *testing.T) {
	cases := []struct {
		wire string
		want string
	}{
		{"2", "MongoDB 2.6 or older"},
		{"3", "MongoDB 3.0"},
		{"4", "MongoDB 3.2"},
		{"5", "MongoDB 3.4"},
		{"6", "MongoDB 3.6"},
	}
	for _, tc := range cases {
		err := formatConnectError(errors.New("failed to connect to MongoDB: server at 10.0.0.1:27017 reports wire version " + tc.wire + ", but this version of the Go driver requires at least 7 (MongoDB 4.0)"))
		if err == nil {
			t.Fatalf("wire %s: expected non-nil error", tc.wire)
		}
		msg := err.Error()
		if !strings.Contains(msg, tc.want) || !strings.Contains(msg, "requires MongoDB 4.0+") {
			t.Fatalf("wire %s: unexpected formatted error: %s", tc.wire, msg)
		}
	}

	// Credentials must still be redacted when a wire-version hint is appended.
	redacted := formatConnectError(errors.New("failed using mongodb://alice:s3cr3t@10.0.0.1:27017: server reports wire version 3, requires at least 7"))
	if strings.Contains(redacted.Error(), "s3cr3t") || !strings.Contains(redacted.Error(), "MongoDB 3.0") {
		t.Fatalf("expected redacted credentials + MongoDB 3.0 hint, got: %v", redacted)
	}

	// Non-wire-version errors must pass through without a hint.
	plain := formatConnectError(errors.New("failed to connect to MongoDB: connection refused"))
	if strings.Contains(plain.Error(), "hint:") {
		t.Fatalf("unexpected hint on non-wire-version error: %v", plain)
	}
}
