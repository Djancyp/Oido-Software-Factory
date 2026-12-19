package triage

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Sealer encrypts project API keys at rest (AES-256-GCM). The project id is
// the associated data, so a sealed key copied to another project won't open.
type Sealer struct{ aead cipher.AEAD }

// LoadSealer reads a 32-byte hex master key (openssl rand -hex 32).
func LoadSealer(file string) (*Sealer, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("%s: want 64 hex characters (openssl rand -hex 32)", file)
	}
	return NewSealer(key)
}

func NewSealer(key []byte) (*Sealer, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead}, nil
}

// Seal returns nonce || ciphertext.
func (s *Sealer) Seal(plain string, ad []byte) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	rand.Read(nonce)
	return s.aead.Seal(nonce, nonce, []byte(plain), ad)
}

var ErrSealed = errors.New("triage: stored API key can't be decrypted (master key changed?)")

func (s *Sealer) Open(sealed, ad []byte) (string, error) {
	n := s.aead.NonceSize()
	if len(sealed) < n {
		return "", ErrSealed
	}
	plain, err := s.aead.Open(nil, sealed[:n], sealed[n:], ad)
	if err != nil {
		return "", ErrSealed
	}
	return string(plain), nil
}
