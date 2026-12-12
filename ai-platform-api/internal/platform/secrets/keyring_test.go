package secrets

import (
	"bytes"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func key(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func TestSealOpen(t *testing.T) {
	k, err := NewKeyring("k2", map[string][]byte{"k1": key(1), "k2": key(2)})
	if err != nil {
		t.Fatal(err)
	}
	org, cred := uuid.New(), uuid.New()
	secret := []byte("sk-segredo-de-teste")

	a, err := k.Seal(secret, AAD(org, cred))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := k.Seal(secret, AAD(org, cred))
	if a.KeyID != "k2" || bytes.Equal(a.Nonce, b.Nonce) || bytes.Contains(a.Ciphertext, secret) {
		t.Fatalf("cifragem inesperada: %+v", a)
	}

	got, err := k.Open(a, AAD(org, cred))
	if err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("Open = %q, %v", got, err)
	}

	// Mover o texto cifrado para outra organização ou outro registro falha.
	for _, aad := range [][]byte{AAD(uuid.New(), cred), AAD(org, uuid.New())} {
		if _, err := k.Open(a, aad); !errors.Is(err, ErrDecrypt) {
			t.Errorf("AAD trocada: erro = %v", err)
		}
	}
	tampered := a
	tampered.Ciphertext = append([]byte{}, a.Ciphertext...)
	tampered.Ciphertext[0] ^= 1
	if _, err := k.Open(tampered, AAD(org, cred)); !errors.Is(err, ErrDecrypt) {
		t.Errorf("texto adulterado: erro = %v", err)
	}
	if _, err := k.Open(Sealed{KeyID: "k9", Nonce: a.Nonce, Ciphertext: a.Ciphertext}, AAD(org, cred)); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("key_id desconhecido: erro = %v", err)
	}
}

func TestOldKeyStillDecrypts(t *testing.T) {
	old, _ := NewKeyring("k1", map[string][]byte{"k1": key(1)})
	org, cred := uuid.New(), uuid.New()
	s, _ := old.Seal([]byte("x"), AAD(org, cred))

	rotated, _ := NewKeyring("k2", map[string][]byte{"k1": key(1), "k2": key(2)})
	if got, err := rotated.Open(s, AAD(org, cred)); err != nil || string(got) != "x" {
		t.Fatalf("Open com chave antiga = %q, %v", got, err)
	}
}

func TestNewKeyringValidation(t *testing.T) {
	if _, err := NewKeyring("k1", map[string][]byte{"k1": key(1)[:16]}); err == nil {
		t.Error("chave curta deveria falhar")
	}
	if _, err := NewKeyring("k2", map[string][]byte{"k1": key(1)}); err == nil {
		t.Error("chave atual ausente deveria falhar")
	}
}
