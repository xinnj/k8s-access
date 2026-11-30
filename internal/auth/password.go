// Package auth provides local password authentication primitives.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Params are the argon2id cost parameters.
type Params struct {
	Memory      uint32
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32
	KeyLength   uint32
}

// DefaultParams are the production argon2id settings.
var DefaultParams = Params{
	Memory:      64 * 1024,
	Iterations:  3,
	Parallelism: 2,
	SaltLength:  16,
	KeyLength:   32,
}

// PasswordHasher hashes and verifies local passwords.
type PasswordHasher struct {
	params Params
}

// NewPasswordHasher returns a hasher. Zero params select DefaultParams.
func NewPasswordHasher(params Params) *PasswordHasher {
	if params == (Params{}) {
		params = DefaultParams
	}
	return &PasswordHasher{params: params}
}

// Hash returns an encoded argon2id hash with a fresh random salt.
func (h *PasswordHasher) Hash(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, h.params.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, h.params.Iterations, h.params.Memory, h.params.Parallelism, h.params.KeyLength)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		h.params.Memory,
		h.params.Iterations,
		h.params.Parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// Verify checks a password against an encoded hash.
func (h *PasswordHasher) Verify(password, encoded string) (bool, error) {
	params, salt, key, err := decodeHash(encoded)
	if err != nil {
		return false, err
	}
	computed := argon2.IDKey([]byte(password), salt, params.Iterations, params.Memory, params.Parallelism, uint32(len(key)))
	return subtle.ConstantTimeCompare(computed, key) == 1, nil
}

// ValidatePassword enforces the local password length policy.
func ValidatePassword(password string) error {
	length := utf8.RuneCountInString(password)
	if length < 8 {
		return errors.New("password must be at least 8 characters")
	}
	if length > 1024 {
		return errors.New("password must be at most 1024 characters")
	}
	return nil
}

func decodeHash(encoded string) (Params, []byte, []byte, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return Params{}, nil, nil, errors.New("invalid password hash format")
	}
	if parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return Params{}, nil, nil, errors.New("unsupported argon2 version")
	}

	var params Params
	for _, field := range strings.Split(parts[3], ",") {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			return Params{}, nil, nil, errors.New("invalid argon2 parameters")
		}
		number, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return Params{}, nil, nil, errors.New("invalid argon2 parameter value")
		}
		switch key {
		case "m":
			params.Memory = uint32(number)
		case "t":
			params.Iterations = uint32(number)
		case "p":
			params.Parallelism = uint8(number)
		default:
			return Params{}, nil, nil, errors.New("unknown argon2 parameter")
		}
	}
	if params.Memory == 0 || params.Iterations == 0 || params.Parallelism == 0 {
		return Params{}, nil, nil, errors.New("missing argon2 parameters")
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return Params{}, nil, nil, errors.New("invalid password salt")
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) == 0 {
		return Params{}, nil, nil, errors.New("invalid password key")
	}
	return params, salt, key, nil
}
