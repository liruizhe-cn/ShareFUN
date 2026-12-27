package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

const (
	PrefixSendDownload  = "sf_sd_"
	PrefixReceiveUpload = "sf_ru_"
	PrefixRelayUpload   = "sf_cu_"
	PrefixRelayDownload = "sf_cd_"
	PrefixRelayRoom     = "sf_rm_"
	PrefixUserActivate  = "sf_in_"
	PrefixUserReset     = "sf_rp_"
)

var (
	tokenRedactRE      = regexp.MustCompile(`\bsf_[a-z]{2}_[A-Za-z0-9_-]{16,80}\b`)
	routeTokenRedactRE = regexp.MustCompile(`(/[srudx]/|/invite/|/join/|/reset/)[A-Za-z0-9_-]{16,80}`)
	querySecretRE      = regexp.MustCompile(`(?i)([?&](?:token|session|setup_token|passcode|dl_ticket)=)[^&\s"']+`)
)

// RedactTokens scrubs capability tokens, route secrets, and query secrets from any log string.
func RedactTokens(s string) string {
	s = tokenRedactRE.ReplaceAllStringFunc(s, func(tok string) string {
		if len(tok) >= 6 {
			return tok[:6] + "[REDACTED]"
		}
		return "[REDACTED]"
	})
	s = routeTokenRedactRE.ReplaceAllString(s, "${1}[REDACTED]")
	s = querySecretRE.ReplaceAllString(s, "${1}[REDACTED]")
	return s
}

// RandomHex returns n random bytes hex-encoded (length = 2*n).
func RandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RandomBase64URL returns n random bytes as unpadded Base64URL.
func RandomBase64URL(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// NewCapabilityToken generates a 192-bit CSPRNG token with structured prefix.
func NewCapabilityToken(prefix string) (raw string, hashHex string, err error) {
	secret, err := RandomBase64URL(24) // 192 bits -> 32 base64url chars
	if err != nil {
		return "", "", err
	}
	raw = prefix + secret
	return raw, HashToken(raw), nil
}

// NewSessionToken generates a 256-bit CSPRNG opaque token and its SHA-256 hex hash.
func NewSessionToken() (raw string, hashHex string, err error) {
	raw, err = RandomBase64URL(32)
	if err != nil {
		return "", "", err
	}
	return raw, HashToken(raw), nil
}

// NewID generates a 128-bit random URL-safe hex ID (non-predictable, non-sequential).
func NewID() string {
	id, err := RandomHex(16)
	if err != nil {
		panic("csprng unavailable: " + err.Error())
	}
	return id
}

// HashToken returns lowercase hex SHA-256 digest of a raw token.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// KeyBox encrypts sensitive metadata at rest (e.g., admin-copyable capability links, TOTP secrets).
type KeyBox struct {
	key []byte // 32 bytes
}

// LoadKeyBox never creates, repairs or rotates a key.
func LoadKeyBox(metaDir string) (*KeyBox, error) {
	path := filepath.Join(metaDir, ".instance.key")
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() != 32 {
		return nil, errors.New("invalid .instance.key: restore the original 32-byte key")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) != 32 {
		return nil, errors.New("invalid instance key size")
	}
	return &KeyBox{key: b}, nil
}

// CreateKeyBox publishes a fully written owner-only file without replacing any existing key.
func CreateKeyBox(metaDir string) (*KeyBox, error) {
	if err := os.MkdirAll(metaDir, 0700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(metaDir, ".new-key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(key); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err = os.Link(f.Name(), filepath.Join(metaDir, ".instance.key")); err != nil {
		return nil, err
	}
	return &KeyBox{key: key}, nil
}

func OpenInstanceKey(metaDir string) (*KeyBox, error) {
	box, err := LoadKeyBox(metaDir)
	if !errors.Is(err, os.ErrNotExist) {
		return box, err
	}
	entries, err := os.ReadDir(metaDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(entries) > 0 {
		return nil, errors.New("existing metadata without .instance.key: restore the matching backup")
	}
	return CreateKeyBox(metaDir)
}

func (k *KeyBox) EncryptString(plaintext string) (string, error) {
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (k *KeyBox) DecryptString(encoded string) (string, error) {
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(data) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	nonce, ct := data[:gcm.NonceSize()], data[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// SignHMAC signs payload with the instance key and returns rawurl-base64 tag.
func (k *KeyBox) SignHMAC(payload string) string {
	mac := hmac.New(sha256.New, k.key)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyHMAC checks payload against a rawurl-base64 tag in constant time.
func (k *KeyBox) VerifyHMAC(payload, sig string) bool {
	expected := k.SignHMAC(payload)
	return hmac.Equal([]byte(expected), []byte(sig))
}

func PrefixForRoute(mode, role string, bidirectional bool) string {
	switch mode {
	case "send":
		return PrefixSendDownload
	case "receive":
		return PrefixReceiveUpload
	case "relay":
		if bidirectional || role == "both" {
			return PrefixRelayRoom
		}
		if role == "upload" {
			return PrefixRelayUpload
		}
		return PrefixRelayDownload
	default:
		return fmt.Sprintf("sf_xx_")
	}
}

func RoutePrefixForToken(prefix string) string {
	switch prefix {
	case PrefixSendDownload:
		return "/s/"
	case PrefixReceiveUpload:
		return "/r/"
	case PrefixRelayUpload:
		return "/u/"
	case PrefixRelayDownload:
		return "/d/"
	case PrefixRelayRoom:
		return "/x/"
	default:
		return "/s/"
	}
}
