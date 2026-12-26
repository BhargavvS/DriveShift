package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"io"
)

// Box encrypts/decrypts tokens with AES-256-GCM. AAD binds ciphertext to a
// specific (user, account) pair, so ciphertext moved between rows fails (FR2).
type Box struct {
	gcm cipher.AEAD
}

func NewBox(key []byte) (*Box, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{gcm: gcm}, nil
}

func AAD(userID, accountID string) []byte {
	return []byte(fmt.Sprintf("driveShift:v1:%s:%s", userID, accountID))
}

func (b *Box) Encrypt(plaintext string, aad []byte) ([]byte, error) {
	nonce := make([]byte, b.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return b.gcm.Seal(nonce, nonce, []byte(plaintext), aad), nil
}

func (b *Box) Decrypt(ciphertext []byte, aad []byte) (string, error) {
	ns := b.gcm.NonceSize()
	if len(ciphertext) < ns {
		return "", fmt.Errorf("ciphertext too short")
	}
	plain, err := b.gcm.Open(nil, ciphertext[:ns], ciphertext[ns:], aad)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
