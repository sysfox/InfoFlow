package aiassist

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

const encPrefixV1 = "v1:"

func deriveAPIKeyEncKey(signingSecret string) ([32]byte, error) {
	if strings.TrimSpace(signingSecret) == "" {
		return [32]byte{}, errors.New("ai encryption signing secret is not configured")
	}
	return sha256.Sum256([]byte("infoflow-ai-settings:" + signingSecret)), nil
}

func encryptAPIKey(signingSecret, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	key, err := deriveAPIKeyEncKey(signingSecret)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("init cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return encPrefixV1 + base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptAPIKey(signingSecret, encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	if !strings.HasPrefix(encoded, encPrefixV1) {
		return "", errors.New("unsupported api key ciphertext format")
	}
	key, err := deriveAPIKeyEncKey(signingSecret)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, encPrefixV1))
	if err != nil {
		return "", fmt.Errorf("decode api key: %w", err)
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("init cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("init gcm: %w", err)
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return "", errors.New("api key ciphertext too short")
	}
	plaintext, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("api key decryption failed")
	}
	return string(plaintext), nil
}

func maskAPIKey(plaintext string) string {
	trimmed := strings.TrimSpace(plaintext)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) < 4 {
		return "****"
	}
	return "****" + trimmed[len(trimmed)-4:]
}
