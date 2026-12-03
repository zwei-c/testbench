package vnc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

func selfSignedTLSConfig(t *testing.T) *tls.Config {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create self-signed cert: %v", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
	}
}

func TestPerformRFBHandshakeNone(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	go func() {
		_, _ = sConn.Write([]byte("RFB 003.008\n"))
		ver := make([]byte, 12)
		_, _ = io.ReadFull(sConn, ver)
		_, _ = sConn.Write([]byte{1, secTypeNone})
		choice := make([]byte, 1)
		_, _ = io.ReadFull(sConn, choice)
		_, _ = sConn.Write([]byte{0, 0, 0, 0})
	}()

	res, err := PerformRFBHandshake(context.Background(), cConn, HandshakeOptions{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("handshake None failed: %v", err)
	}
	if res.SecurityType != "None" || res.RFBVersion != "RFB 003.008" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestPerformRFBHandshakeVNCAuthSuccessAndErrors(t *testing.T) {
	const wantPassword = "secret12"
	challenge := []byte("0123456789abcdef")
	wantResp, err := encryptVNCChallenge(challenge, wantPassword)
	if err != nil {
		t.Fatalf("encryptVNCChallenge: %v", err)
	}

	// Case 1: missing password triggers AuthCodeRequired.
	{
		cConn, sConn := net.Pipe()
		go func() {
			defer sConn.Close()
			_, _ = sConn.Write([]byte("RFB 003.008\n"))
			_, _ = io.ReadFull(sConn, make([]byte, 12))
			_, _ = sConn.Write([]byte{1, secTypeVNCAuth})
			_, _ = io.ReadFull(sConn, make([]byte, 1))
			_, _ = sConn.Write(challenge)
		}()
		_, err := PerformRFBHandshake(context.Background(), cConn, HandshakeOptions{Timeout: 3 * time.Second})
		_ = cConn.Close()
		var authErr *AuthError
		if !errors.As(err, &authErr) || authErr.Code != AuthCodeRequired {
			t.Fatalf("expected AuthCodeRequired, got %v", err)
		}
	}

	// Case 2: wrong password returns AuthCodeFailed with server reason.
	{
		cConn, sConn := net.Pipe()
		go func() {
			defer sConn.Close()
			_, _ = sConn.Write([]byte("RFB 003.008\n"))
			_, _ = io.ReadFull(sConn, make([]byte, 12))
			_, _ = sConn.Write([]byte{1, secTypeVNCAuth})
			_, _ = io.ReadFull(sConn, make([]byte, 1))
			_, _ = sConn.Write(challenge)
			got := make([]byte, 16)
			_, _ = io.ReadFull(sConn, got)
			_ = binary.Write(sConn, binary.BigEndian, uint32(1))
			msg := "Authentication failed"
			_ = binary.Write(sConn, binary.BigEndian, uint32(len(msg)))
			_, _ = sConn.Write([]byte(msg))
		}()
		_, err := PerformRFBHandshake(context.Background(), cConn, HandshakeOptions{Password: "wrongpw", Timeout: 3 * time.Second})
		_ = cConn.Close()
		var authErr *AuthError
		if !errors.As(err, &authErr) || authErr.Code != AuthCodeFailed {
			t.Fatalf("expected AuthCodeFailed, got %v", err)
		}
	}

	// Case 3: correct password succeeds and leaves stream right before ClientInit.
	{
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()
		go func() {
			_, _ = sConn.Write([]byte("RFB 003.008\n"))
			_, _ = io.ReadFull(sConn, make([]byte, 12))
			_, _ = sConn.Write([]byte{1, secTypeVNCAuth})
			_, _ = io.ReadFull(sConn, make([]byte, 1))
			_, _ = sConn.Write(challenge)
			got := make([]byte, 16)
			_, _ = io.ReadFull(sConn, got)
			if string(got) != string(wantResp) {
				_ = binary.Write(sConn, binary.BigEndian, uint32(1))
				return
			}
			_ = binary.Write(sConn, binary.BigEndian, uint32(0))
		}()

		res, err := PerformRFBHandshake(context.Background(), cConn, HandshakeOptions{Password: wantPassword, Timeout: 3 * time.Second})
		if err != nil {
			t.Fatalf("handshake VncAuth failed: %v", err)
		}
		if res.SecurityType != "VncAuth" {
			t.Fatalf("expected VncAuth, got %s", res.SecurityType)
		}
	}
}

func TestPerformRFBHandshakeVeNCryptX509Vnc(t *testing.T) {
	const pw = "tlspass1"
	challenge := []byte("fedcba9876543210")
	wantResp, err := encryptVNCChallenge(challenge, pw)
	if err != nil {
		t.Fatalf("encryptVNCChallenge: %v", err)
	}
	tlsCfg := selfSignedTLSConfig(t)

	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	serverErrCh := make(chan error, 1)
	go func() {
		_, _ = sConn.Write([]byte("RFB 003.008\n"))
		_, _ = io.ReadFull(sConn, make([]byte, 12))
		_, _ = sConn.Write([]byte{1, secTypeVeNCrypt})
		_, _ = io.ReadFull(sConn, make([]byte, 1))
		// VeNCrypt 0.2
		_, _ = sConn.Write([]byte{0, 2})
		_, _ = io.ReadFull(sConn, make([]byte, 2))
		_, _ = sConn.Write([]byte{0}) // OK
		// Subtypes: TLSVnc (ADH) + X509Vnc
		_, _ = sConn.Write([]byte{2})
		_ = binary.Write(sConn, binary.BigEndian, veNCryptTLSVnc)
		_ = binary.Write(sConn, binary.BigEndian, veNCryptX509Vnc)
		var chosen uint32
		if err := binary.Read(sConn, binary.BigEndian, &chosen); err != nil {
			serverErrCh <- err
			return
		}
		if chosen != veNCryptX509Vnc {
			serverErrCh <- errors.New("expected X509Vnc subtype")
			return
		}
		_, _ = sConn.Write([]byte{1}) // proceed with TLS
		tlsServer := tls.Server(sConn, tlsCfg)
		if err := tlsServer.Handshake(); err != nil {
			serverErrCh <- err
			return
		}
		_, _ = tlsServer.Write(challenge)
		got := make([]byte, 16)
		if _, err := io.ReadFull(tlsServer, got); err != nil {
			serverErrCh <- err
			return
		}
		if string(got) != string(wantResp) {
			_ = binary.Write(tlsServer, binary.BigEndian, uint32(1))
			serverErrCh <- errors.New("wrong VNC challenge response")
			return
		}
		_ = binary.Write(tlsServer, binary.BigEndian, uint32(0))
		// Verify ClientInit arrives encrypted over TLS!
		ci := make([]byte, 1)
		if _, err := io.ReadFull(tlsServer, ci); err != nil {
			serverErrCh <- err
			return
		}
		_, _ = tlsServer.Write([]byte("OK"))
		serverErrCh <- nil
	}()

	res, err := PerformRFBHandshake(context.Background(), cConn, HandshakeOptions{
		Password:        pw,
		IgnoreTLSVerify: true,
		ServerName:      "127.0.0.1",
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("VeNCrypt X509Vnc failed: %v", err)
	}
	if res.SecurityType != "VeNCrypt/X509Vnc" {
		t.Fatalf("unexpected security type: %s", res.SecurityType)
	}
	if _, err := res.Conn.Write([]byte{1}); err != nil {
		t.Fatalf("write ClientInit: %v", err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(res.Conn, reply); err != nil {
		t.Fatalf("read TLS reply: %v", err)
	}
	if string(reply) != "OK" {
		t.Fatalf("expected OK over TLS, got %q", string(reply))
	}
	if sErr := <-serverErrCh; sErr != nil {
		t.Fatalf("server error: %v", sErr)
	}
}

func TestPerformRFBHandshakeVeNCryptADHOnlyFallbackAndDiagnostic(t *testing.T) {
	// Case A: Server offers [VeNCrypt, VncAuth] where VeNCrypt only has TLSVnc -> errRetryWithoutVeNCrypt.
	{
		cConn, sConn := net.Pipe()
		go func() {
			defer sConn.Close()
			_, _ = sConn.Write([]byte("RFB 003.008\n"))
			_, _ = io.ReadFull(sConn, make([]byte, 12))
			_, _ = sConn.Write([]byte{2, secTypeVeNCrypt, secTypeVNCAuth})
			_, _ = io.ReadFull(sConn, make([]byte, 1))
			_, _ = sConn.Write([]byte{0, 2})
			_, _ = io.ReadFull(sConn, make([]byte, 2))
			_, _ = sConn.Write([]byte{0})
			_, _ = sConn.Write([]byte{1})
			_ = binary.Write(sConn, binary.BigEndian, veNCryptTLSVnc)
		}()
		_, err := PerformRFBHandshake(context.Background(), cConn, HandshakeOptions{
			Password: "pw",
			Tunneled: false,
			Timeout:  3 * time.Second,
		})
		_ = cConn.Close()
		if !errors.Is(err, errRetryWithoutVeNCrypt) {
			t.Fatalf("expected errRetryWithoutVeNCrypt, got %v", err)
		}
	}

	// Case B: Server offers ONLY VeNCrypt with TLSVnc -> actionable ADH error message.
	{
		cConn, sConn := net.Pipe()
		go func() {
			defer sConn.Close()
			_, _ = sConn.Write([]byte("RFB 003.008\n"))
			_, _ = io.ReadFull(sConn, make([]byte, 12))
			_, _ = sConn.Write([]byte{1, secTypeVeNCrypt})
			_, _ = io.ReadFull(sConn, make([]byte, 1))
			_, _ = sConn.Write([]byte{0, 2})
			_, _ = io.ReadFull(sConn, make([]byte, 2))
			_, _ = sConn.Write([]byte{0})
			_, _ = sConn.Write([]byte{1})
			_ = binary.Write(sConn, binary.BigEndian, veNCryptTLSVnc)
		}()
		_, err := PerformRFBHandshake(context.Background(), cConn, HandshakeOptions{
			Password: "pw",
			Tunneled: false,
			Timeout:  3 * time.Second,
		})
		_ = cConn.Close()
		if err == nil || errors.Is(err, errRetryWithoutVeNCrypt) {
			t.Fatalf("expected clear ADH error, got %v", err)
		}
	}
}
