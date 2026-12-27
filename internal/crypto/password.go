package crypto

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	argonMemory      uint32 = 64 * 1024 // 64 MiB
	argonIterations  uint32 = 3
	argonParallelism uint8  = 1
	argonSaltLen            = 16
	argonKeyLen      uint32 = 32
)

// Concurrency semaphore protecting against Argon2id OOM-DoS (Agent 12 Blocker B6).
var argonSem = make(chan struct{}, 2)

var ErrHashBusy = errors.New("authentication subsystem busy, please retry")

// DummyHash is used to equalize timing when a username does not exist.
var DummyHash string

func init() {
	salt := make([]byte, argonSaltLen)
	_, _ = rand.Read(salt)
	key := argon2.IDKey([]byte("sharefun-dummy-password"), salt, argonIterations, argonMemory, argonParallelism, argonKeyLen)
	DummyHash = formatPHC(salt, key)
}

func acquireArgon(ctx context.Context) error {
	select {
	case argonSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ErrHashBusy
	}
}

func releaseArgon() {
	<-argonSem
}

func formatPHC(salt, key []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argonMemory,
		argonIterations,
		argonParallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
}

// HashPassword hashes a human password or passcode using Argon2id with concurrency semaphore.
func HashPassword(ctx context.Context, password string) (string, error) {
	if err := acquireArgon(ctx); err != nil {
		return "", err
	}
	defer releaseArgon()

	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonIterations, argonMemory, argonParallelism, argonKeyLen)
	return formatPHC(salt, key), nil
}

// VerifyPassword verifies password against PHC-encoded Argon2id hash in constant time.
func VerifyPassword(ctx context.Context, password, encoded string) (bool, error) {
	if err := acquireArgon(ctx); err != nil {
		return false, err
	}
	defer releaseArgon()

	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("invalid hash format")
	}
	var mem, iter uint32
	var par uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iter, &par); err != nil {
		return false, err
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, err
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, err
	}
	derived := argon2.IDKey([]byte(password), salt, iter, mem, par, uint32(len(expected)))
	return subtle.ConstantTimeCompare(derived, expected) == 1, nil
}
