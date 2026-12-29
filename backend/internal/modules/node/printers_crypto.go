package node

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

func derivePrinterCredKey(secret string) [32]byte {
	return sha256.Sum256([]byte("infoflow-printer-cred:" + secret))
}

func encryptPrinterSecret(secretKey, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	key := derivePrinterCredKey(secretKey)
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

func decryptPrinterSecret(secretKey, encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	if !strings.HasPrefix(encoded, encPrefixV1) {
		return "", errors.New("unsupported credential ciphertext format")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, encPrefixV1))
	if err != nil {
		return "", fmt.Errorf("decode credential: %w", err)
	}
	key := derivePrinterCredKey(secretKey)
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
		return "", errors.New("credential ciphertext too short")
	}
	plaintext, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("credential decryption failed")
	}
	return string(plaintext), nil
}

func maskAccessCode(code string) string {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) < 4 {
		return "****"
	}
	return "****" + trimmed[len(trimmed)-4:]
}
