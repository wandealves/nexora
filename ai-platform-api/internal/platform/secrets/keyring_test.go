package secrets

import (
	"bytes"
	"encoding/hex"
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

// Mesmo vetor de ai-agent-engine/tests/test_security.py: o engine decifra o
// que o Go cifra, com o mesmo AAD e o mesmo layout (nonce de 12 bytes e tag
// no fim do texto cifrado).
func TestOpenEngineVector(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	nonce := make([]byte, 12)
	for i := range nonce {
		nonce[i] = byte(i)
	}
	ct, _ := hex.DecodeString("3469fb6da091ad69a025f2a6c58c0b19e662af782a7140e8ba14f78591bbf33abc")
	org := uuid.MustParse("01000000-0000-7000-8000-000000000001")
	cred := uuid.MustParse("01000000-0000-7000-8000-000000000002")

	k, err := NewKeyring("c1", map[string][]byte{"c1": key})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := k.Open(Sealed{KeyID: "c1", Nonce: nonce, Ciphertext: ct}, AAD(org, cred))
	if err != nil || string(plain) != "sk-vetor-de-teste" {
		t.Fatalf("Open = %q, %v", plain, err)
	}
}
