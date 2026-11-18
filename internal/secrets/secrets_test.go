package secrets

import (
	"bytes"
	"testing"
)

func TestSealOpen(t *testing.T) {
	kr, err := NewKeyring("current-key")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := kr.Seal([]byte("refresh-token"), []byte("conn-1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("refresh-token")) {
		t.Fatal("plaintext visible in ciphertext")
	}
	got, err := kr.Open(sealed, []byte("conn-1"))
	if err != nil || string(got) != "refresh-token" {
		t.Fatalf("Open = %q, %v", got, err)
	}
	if _, err := kr.Open(sealed, []byte("conn-2")); err == nil {
		t.Fatal("ciphertext opened under another row's associated data")
	}
}

func TestRotation(t *testing.T) {
	old, _ := NewKeyring("old-key")
	sealed, _ := old.Seal([]byte("tok"), []byte("c"))

	rotated, _ := NewKeyring("new-key", "old-key")
	if !rotated.NeedsRotation(sealed) {
		t.Fatal("old ciphertext should need rotation")
	}
	got, err := rotated.Open(sealed, []byte("c"))
	if err != nil || string(got) != "tok" {
		t.Fatalf("previous key should still open: %q, %v", got, err)
	}
	resealed, _ := rotated.Seal(got, []byte("c"))
	if rotated.NeedsRotation(resealed) {
		t.Fatal("fresh ciphertext should not need rotation")
	}

	dropped, _ := NewKeyring("new-key")
	if _, err := dropped.Open(sealed, []byte("c")); err == nil {
		t.Fatal("opened without the key that sealed it")
	}
}
