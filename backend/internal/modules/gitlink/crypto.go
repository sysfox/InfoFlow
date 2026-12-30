package gitlink

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const encPrefixV1 = "v1:"

func deriveSecretKey(secret string) [32]byte {
	return sha256.Sum256([]byte("infoflow-git-webhook:" + secret))
}

func encryptSecret(signingSecret, plaintext string) (string, error) {
	if signingSecret == "" {
		return "", errors.New("server signing secret is not configured")
	}
	if plaintext == "" {
		return "", errors.New("webhook secret cannot be empty")
	}
	key := deriveSecretKey(signingSecret)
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

func decryptSecret(signingSecret, encoded string) (string, error) {
	if signingSecret == "" {
		return "", errors.New("server signing secret is not configured")
	}
	if encoded == "" {
		return "", errors.New("webhook secret is missing")
	}
	if !strings.HasPrefix(encoded, encPrefixV1) {
		return "", errors.New("unsupported ciphertext format")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, encPrefixV1))
	if err != nil {
		return "", fmt.Errorf("decode secret: %w", err)
	}
	key := deriveSecretKey(signingSecret)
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
		return "", errors.New("ciphertext too short")
	}
	plaintext, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("secret decryption failed")
	}
	return string(plaintext), nil
}

func generateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func generateSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
