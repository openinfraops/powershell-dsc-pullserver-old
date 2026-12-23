package engine

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"testing"
	"time"
)

// newTestMofSigner builds a real RSA signer + matching certificate for the
// portable MofSigner (R8).
func newTestMofSigner(t *testing.T) (MofSigner, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	return NewMofSigner(key, cert), key
}

func mofChecksum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TestMofSignerSignsAndVerifies: the portable signer produces a PKCS1v15
// SHA-256 signature over the applied checksum and verifies it with the
// certificate's public key (R8).
func TestMofSignerSignsAndVerifies(t *testing.T) {
	signer, _ := newTestMofSigner(t)
	checksum := mofChecksum([]byte("// mof"))
	sig, err := signer.Sign(checksum)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if sig == "" {
		t.Fatalf("empty signature")
	}
	if !signer.Verify(checksum, sig) {
		t.Fatalf("Verify must accept the signature it produced")
	}
}

// TestMofSignerRejectsTamper: a signature over one checksum does not verify for a
// different checksum, and a tampered signature is rejected (R8 fail closed).
func TestMofSignerRejectsTamper(t *testing.T) {
	signer, _ := newTestMofSigner(t)
	cs1 := mofChecksum([]byte("// mof v1"))
	cs2 := mofChecksum([]byte("// mof v2"))
	sig, err := signer.Sign(cs1)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if signer.Verify(cs2, sig) {
		t.Fatalf("Verify must reject a signature for a different checksum")
	}
	// A flipped signature byte must fail.
	raw := []byte(sig)
	raw[0] ^= 0xFF
	if signer.Verify(cs1, string(raw)) {
		t.Fatalf("Verify must reject a tampered signature")
	}
}

// TestMofSignerNilKeyErrors: a signer with no private key cannot sign (the
// engine degrades to hash-only when Signer is nil, but a non-nil signer must be
// usable).
func TestMofSignerNilKeyErrors(t *testing.T) {
	sig, err := (&rsaMofSigner{}).Sign("abc")
	if err == nil {
		t.Fatalf("Sign with no key must error, got sig %q", sig)
	}
}

// --- fake signer for the R8/R9 integrity tests ---

// fakeMofSigner is a deterministic fake: Sign returns "sig-<checksum>" and
// Verify accepts exactly that, so tests can drive signing without a real key.
type fakeMofSigner struct {
	signFn   func(string) (string, error)
	last     string
	lastSig  string
	callSign int
}

func (f *fakeMofSigner) Sign(checksum string) (string, error) {
	f.callSign++
	f.last = checksum
	if f.signFn != nil {
		sig, err := f.signFn(checksum)
		f.lastSig = sig
		return sig, err
	}
	f.lastSig = "sig-" + checksum
	return f.lastSig, nil
}

func (f *fakeMofSigner) Verify(checksum, sig string) bool {
	return sig == "sig-"+checksum
}
