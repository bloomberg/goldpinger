// Copyright 2026 Anton Tuzov
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package restapi

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-openapi/loads"
	flags "github.com/jessevdk/go-flags"

	"github.com/bloomberg/goldpinger/v3/pkg/restapi/operations"
)

func writeSelfSignedCertificate(t *testing.T) (string, string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}

	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		t.Fatalf("write certificate: %v", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certPath, keyPath
}

func startTLSServer(t *testing.T) (string, func()) {
	t.Helper()

	certPath, keyPath := writeSelfSignedCertificate(t)
	spec, err := loads.Analyzed(SwaggerJSON, "")
	if err != nil {
		t.Fatalf("analyze swagger spec: %v", err)
	}
	api := operations.NewGoldpingerAPI(spec)
	server := NewServer(api)
	server.ConfigureAPI()
	server.EnabledListeners = []string{schemeHTTPS}
	server.TLSHost = "127.0.0.1"
	server.TLSPort = 0
	server.TLSCertificate = flags.Filename(certPath)
	server.TLSCertificateKey = flags.Filename(keyPath)
	server.TLSReadTimeout = time.Second
	server.TLSWriteTimeout = time.Second
	server.TLSKeepAlive = time.Second

	if err := server.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	listener, err := server.TLSListener()
	if err != nil {
		t.Fatalf("TLS listener: %v", err)
	}
	addr := listener.Addr().String()

	done := make(chan error, 1)
	go func() {
		done <- server.Serve()
	}()

	return addr, func() {
		if err := server.Shutdown(); err != nil {
			t.Errorf("shutdown: %v", err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop after shutdown")
		}
	}
}

func dialTLS(t *testing.T, addr string, curves []tls.CurveID) *tls.Conn {
	t.Helper()

	conn, err := tls.Dial("tcp", addr, &tls.Config{
		InsecureSkipVerify: true, // test server uses a self-signed certificate
		MinVersion:         tls.VersionTLS12,
		CurvePreferences:   curves,
	})
	if err != nil {
		t.Fatalf("TLS handshake with curves %v: %v", curves, err)
	}
	return conn
}

func TestHTTPSListenerOffersX25519(t *testing.T) {
	addr, shutdown := startTLSServer(t)
	defer shutdown()

	conn := dialTLS(t, addr, []tls.CurveID{tls.X25519})
	defer conn.Close()

	if got := conn.ConnectionState().CurveID; got != tls.X25519 {
		t.Fatalf("negotiated curve %v, want %v", got, tls.X25519)
	}
}

func TestHTTPSListenerUsesDefaultCurvePreferences(t *testing.T) {
	addr, shutdown := startTLSServer(t)
	defer shutdown()

	conn := dialTLS(t, addr, nil)
	defer conn.Close()

	if got := conn.ConnectionState().CurveID; got != tls.X25519MLKEM768 {
		t.Fatalf("default handshake negotiated curve %v, want %v", got, tls.X25519MLKEM768)
	}
}
