package engine

import (
	"crypto/sha256"
	"encoding/hex"
)

func mofChecksum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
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
