// Package secrets cifra segredos de usuários (API keys de provedores) com
// AES-256-GCM antes de gravá-los no banco.
//
// Formato (também usado pelo engine em Python para decifrar):
//   - chave: 32 bytes, identificada por key_id (permite rotação);
//   - nonce: 12 bytes aleatórios por cifragem;
//   - AAD:   organization_id (16 bytes) || credential_id (16 bytes), o que
//     impede mover um texto cifrado para outra organização ou outro registro;
//   - ciphertext: saída do GCM (texto cifrado com a tag de 16 bytes no fim).
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

var (
	ErrUnknownKey = errors.New("secrets: key_id desconhecido")
	ErrDecrypt    = errors.New("secrets: falha ao decifrar")
)

// Keyring guarda a chave atual (usada para cifrar) e as antigas (só decifram).
type Keyring struct {
	current string
	aeads   map[string]cipher.AEAD
}

// NewKeyring recebe as chaves por key_id; currentID precisa estar entre elas.
func NewKeyring(currentID string, keys map[string][]byte) (*Keyring, error) {
	k := &Keyring{current: currentID, aeads: make(map[string]cipher.AEAD, len(keys))}
	for id, key := range keys {
		if id == "" {
			return nil, errors.New("secrets: key_id vazio")
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("secrets: a chave %q precisa ter 32 bytes, tem %d", id, len(key))
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		k.aeads[id] = aead
	}
	if _, ok := k.aeads[currentID]; !ok {
		return nil, fmt.Errorf("secrets: chave atual %q não informada", currentID)
	}
	return k, nil
}

// Sealed é o que vai para a tabela credentials.
type Sealed struct {
	KeyID      string
	Nonce      []byte
	Ciphertext []byte
}

// AAD vincula o segredo à organização e ao registro.
func AAD(organizationID, credentialID uuid.UUID) []byte {
	aad := make([]byte, 0, 32)
	aad = append(aad, organizationID[:]...)
	return append(aad, credentialID[:]...)
}

func (k *Keyring) Seal(plaintext, aad []byte) (Sealed, error) {
	aead := k.aeads[k.current]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return Sealed{}, err
	}
	return Sealed{KeyID: k.current, Nonce: nonce, Ciphertext: aead.Seal(nil, nonce, plaintext, aad)}, nil
}

func (k *Keyring) Open(s Sealed, aad []byte) ([]byte, error) {
	aead, ok := k.aeads[s.KeyID]
	if !ok {
		return nil, ErrUnknownKey
	}
	if len(s.Nonce) != aead.NonceSize() {
		return nil, ErrDecrypt
	}
	plain, err := aead.Open(nil, s.Nonce, s.Ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plain, nil
}
