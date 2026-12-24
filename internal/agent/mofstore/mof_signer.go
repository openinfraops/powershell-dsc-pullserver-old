package mofstore

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
)

// MofSigner signs and verifies the applied-configuration checksum so a tampered
// stored MOF or a substituted state file is detected (brief §7.4, R8). Only the
// holder of the agent's private key can produce a valid signature, so the check
// proves origin (a local administrator could still copy the key and sign, see the
// documented limit in doc/agent/README.md). The real key must be the agent's
// non-exportable certificate key; on Windows that is the LocalMachine\My key
// (review S1, spike-gated), on other platforms the portable software key.
type MofSigner interface {
	// Sign returns the base64 PKCS1v15 SHA-256 signature over the canonical
	// applied-checksum string (the checksum itself).
	Sign(checksum string) (string, error)
	// Verify reports whether sig is a valid signature for checksum.
	Verify(checksum, sig string) bool
}

// NewMofSigner builds a MofSigner that signs with the agent's crypto.Signer and
// verifies with the certificate's public key (R8). The signer must be the
// private key corresponding to cert.
func NewMofSigner(signer crypto.Signer, cert *x509.Certificate) MofSigner {
	return &rsaMofSigner{signer: signer, pub: cert.PublicKey}
}

// rsaMofSigner is the portable signer: PKCS1v15 SHA-256. It works with an RSA
// private key and would also accept any crypto.Signer that signs PKCS1v15 for
// SHA-256 (e.g. the Windows CAPI-backed signer over the non-exportable key).
type rsaMofSigner struct {
	signer crypto.Signer
	pub    crypto.PublicKey
}

func (s *rsaMofSigner) Sign(checksum string) (string, error) {
	if s.signer == nil {
		return "", fmt.Errorf("mofstore: mof signer has no private key")
	}
	hash := sha256.Sum256([]byte(checksum))
	sig, err := s.signer.Sign(rand.Reader, hash[:], crypto.SHA256)
	if err != nil {
		return "", fmt.Errorf("mofstore: sign mof checksum: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

func (s *rsaMofSigner) Verify(checksum, sig string) bool {
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	pub, ok := s.pub.(*rsa.PublicKey)
	if !ok {
		return false
	}
	hash := sha256.Sum256([]byte(checksum))
	return rsa.VerifyPKCS1v15(pub, crypto.SHA256, hash[:], raw) == nil
}
