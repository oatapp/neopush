package config

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

var (
	// ErrInvalidKey indicates a master key is malformed or not 32 bytes (AES-256).
	ErrInvalidKey = errors.New("invalid aes-256 key")
	// ErrInvalidCiphertext indicates an encrypted blob lacks a valid version prefix or nonce.
	ErrInvalidCiphertext = errors.New("invalid ciphertext format")
	// ErrUnknownKeyVersion indicates the ciphertext references a key version not present in the key ring.
	ErrUnknownKeyVersion = errors.New("unknown key version")
	// ErrDecryptFailed indicates AES-GCM authentication or decryption failed.
	ErrDecryptFailed = errors.New("aes-gcm decryption failed")
)

// KeyRing encrypts and decrypts secrets using AES-256-GCM with version-prefixed ciphertexts.
// Ciphertext wire format: "<version>:<12-byte nonce><ciphertext+tag>".
type KeyRing struct {
	activeVersion string
	ciphers       map[string]cipher.AEAD
}

// NewKeyRing builds a KeyRing from hex-encoded 32-byte AES-256 keys keyed by version name.
func NewKeyRing(activeVersion string, hexKeys map[string]string) (*KeyRing, error) {
	if activeVersion == "" {
		return nil, fmt.Errorf("%w: active version is empty", ErrInvalidKey)
	}
	if len(hexKeys) == 0 {
		return nil, fmt.Errorf("%w: key map is empty", ErrInvalidKey)
	}
	ciphers := make(map[string]cipher.AEAD, len(hexKeys))
	for ver, rawHex := range hexKeys {
		if ver == "" || bytes.ContainsRune([]byte(ver), ':') {
			return nil, fmt.Errorf("%w: invalid version %q", ErrInvalidKey, ver)
		}
		keyBytes, err := hex.DecodeString(rawHex)
		if err != nil {
			return nil, fmt.Errorf("%w: decode hex for %q: %w", ErrInvalidKey, ver, err)
		}
		if len(keyBytes) != 32 {
			return nil, fmt.Errorf("%w: key %q has %d bytes, want 32", ErrInvalidKey, ver, len(keyBytes))
		}
		block, err := aes.NewCipher(keyBytes)
		if err != nil {
			return nil, fmt.Errorf("create aes cipher for %q: %w", ver, err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, fmt.Errorf("create gcm for %q: %w", ver, err)
		}
		ciphers[ver] = gcm
	}
	if _, ok := ciphers[activeVersion]; !ok {
		return nil, fmt.Errorf("%w: active version %q missing", ErrUnknownKeyVersion, activeVersion)
	}
	return &KeyRing{
		activeVersion: activeVersion,
		ciphers:       ciphers,
	}, nil
}

// ActiveVersion returns the key version used for new encryptions.
func (k *KeyRing) ActiveVersion() string {
	return k.activeVersion
}

// Encrypt seals plaintext using the active AES-256-GCM key and binds the key version as AAD.
func (k *KeyRing) Encrypt(plaintext []byte) ([]byte, error) {
	gcm := k.ciphers[k.activeVersion]
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate gcm nonce: %w", err)
	}
	prefix := []byte(k.activeVersion + ":")
	sealed := gcm.Seal(nil, nonce, plaintext, prefix)

	out := make([]byte, 0, len(prefix)+len(nonce)+len(sealed))
	out = append(out, prefix...)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

// Decrypt opens a version-prefixed ciphertext using the matching key from the ring.
func (k *KeyRing) Decrypt(ciphertext []byte) ([]byte, error) {
	sep := bytes.IndexByte(ciphertext, ':')
	if sep <= 0 {
		return nil, fmt.Errorf("%w: missing version prefix", ErrInvalidCiphertext)
	}
	ver := string(ciphertext[:sep])
	gcm, ok := k.ciphers[ver]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownKeyVersion, ver)
	}
	prefix := ciphertext[:sep+1]
	rest := ciphertext[sep+1:]
	nonceSize := gcm.NonceSize()
	if len(rest) < nonceSize+gcm.Overhead() {
		return nil, fmt.Errorf("%w: payload shorter than nonce and tag", ErrInvalidCiphertext)
	}
	nonce := rest[:nonceSize]
	sealed := rest[nonceSize:]
	plain, err := gcm.Open(nil, nonce, sealed, prefix)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecryptFailed, err)
	}
	return plain, nil
}

// NeedsRotation reports whether ciphertext was encrypted with a non-active key version.
func (k *KeyRing) NeedsRotation(ciphertext []byte) (bool, error) {
	sep := bytes.IndexByte(ciphertext, ':')
	if sep <= 0 {
		return false, fmt.Errorf("%w: missing version prefix", ErrInvalidCiphertext)
	}
	return string(ciphertext[:sep]) != k.activeVersion, nil
}

// ReEncrypt decrypts ciphertext with its original key version and re-encrypts it under the active version.
func (k *KeyRing) ReEncrypt(ciphertext []byte) ([]byte, error) {
	plain, err := k.Decrypt(ciphertext)
	if err != nil {
		return nil, err
	}
	return k.Encrypt(plain)
}
