// Package secrets seals small credentials (upstream refresh tokens) at rest.
//
// Keys are derived from operator-supplied key material with HKDF-SHA256, and
// every ciphertext records which key sealed it, so the key material can be
// rotated: set the new value as the current key, keep the old one as a
// previous key until Rotate has re-sealed everything, then drop it.
//
// Callers pass associated data (for example a connection ID) that must match
// on Open, so a ciphertext copied onto another row will not decrypt.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

const (
	format  byte = 1
	hkdfCtx      = "assistant-gateway/secrets/v1"
	idLen        = 4
)

var ErrDecrypt = errors.New("secrets: cannot decrypt (wrong key, or data moved between rows)")

type key struct {
	id   [idLen]byte
	aead cipher.AEAD
}

// Keyring seals with its current key and opens with any key it holds.
type Keyring struct {
	current key
	byID    map[[idLen]byte]key
}

// NewKeyring derives keys from the current key material and any previous ones
// still needed to open older ciphertexts.
func NewKeyring(current string, previous ...string) (*Keyring, error) {
	if current == "" {
		return nil, errors.New("secrets: encryption key is empty")
	}
	kr := &Keyring{byID: map[[idLen]byte]key{}}
	for i, material := range append([]string{current}, previous...) {
		if material == "" {
			continue
		}
		k, err := derive(material)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			kr.current = k
		}
		kr.byID[k.id] = k
	}
	return kr, nil
}

func derive(material string) (key, error) {
	var k key
	// The key ID is a fingerprint of the material, not of the derived key, so
	// it reveals nothing useful and stays stable across restarts.
	fp := sha256.Sum256([]byte("assistant-gateway/key-id\x00" + material))
	copy(k.id[:], fp[:idLen])
	raw, err := hkdf.Key(sha256.New, []byte(material), nil, hkdfCtx, 32)
	if err != nil {
		return k, err
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return k, err
	}
	k.aead, err = cipher.NewGCM(block)
	return k, err
}

// CurrentKeyID identifies the sealing key, for storing next to ciphertexts.
func (kr *Keyring) CurrentKeyID() string { return hex.EncodeToString(kr.current.id[:]) }

// Seal returns format || key id || nonce || ciphertext.
func (kr *Keyring) Seal(plain, ad []byte) ([]byte, error) {
	k := kr.current
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{format}, k.id[:]...)
	out = append(out, nonce...)
	return k.aead.Seal(out, nonce, plain, ad), nil
}

func (kr *Keyring) Open(sealed, ad []byte) ([]byte, error) {
	if len(sealed) < 1+idLen || sealed[0] != format {
		return nil, fmt.Errorf("secrets: unknown ciphertext format")
	}
	var id [idLen]byte
	copy(id[:], sealed[1:1+idLen])
	k, ok := kr.byID[id]
	if !ok {
		return nil, fmt.Errorf("secrets: sealed with key %x, which is not configured", id)
	}
	rest := sealed[1+idLen:]
	ns := k.aead.NonceSize()
	if len(rest) < ns {
		return nil, ErrDecrypt
	}
	plain, err := k.aead.Open(nil, rest[:ns], rest[ns:], ad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plain, nil
}

// NeedsRotation reports whether sealed was made with a key other than the current one.
func (kr *Keyring) NeedsRotation(sealed []byte) bool {
	return len(sealed) < 1+idLen || [idLen]byte(sealed[1:1+idLen]) != kr.current.id
}
