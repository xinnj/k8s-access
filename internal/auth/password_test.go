package auth

import (
	"strings"
	"testing"
)

func testParams() Params {
	return Params{
		Memory:      8 * 1024,
		Iterations:  1,
		Parallelism: 1,
		SaltLength:  16,
		KeyLength:   32,
	}
}

func TestPasswordHashRoundTrip(t *testing.T) {
	hasher := NewPasswordHasher(testParams())
	const password = "correct horse battery staple"

	encoded, err := hasher.Hash(password)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if !strings.HasPrefix(encoded, "$argon2id$v=19$") {
		t.Fatalf("hash does not use argon2id v19: %q", encoded)
	}

	ok, err := hasher.Verify(password, encoded)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !ok {
		t.Fatal("Verify rejected the correct password")
	}

	ok, err = hasher.Verify("wrong password", encoded)
	if err != nil {
		t.Fatalf("Verify wrong: %v", err)
	}
	if ok {
		t.Fatal("Verify accepted the wrong password")
	}
}

func TestPasswordHashUsesFreshSalt(t *testing.T) {
	hasher := NewPasswordHasher(testParams())
	first, err := hasher.Hash("same password")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	second, err := hasher.Hash("same password")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if first == second {
		t.Fatal("two hashes of the same password are identical")
	}
}

func TestVerifyRejectsMalformedHashes(t *testing.T) {
	hasher := NewPasswordHasher(testParams())
	for _, encoded := range []string{
		"",
		"not-a-hash",
		"$argon2id$v=19$m=8192,t=1,p=1$bad",
		"$argon2i$v=19$m=8192,t=1,p=1$c2FsdA$aGFzaA",
	} {
		ok, err := hasher.Verify("password", encoded)
		if ok || err == nil {
			t.Fatalf("Verify(%q) = %v, %v; want false and an error", encoded, ok, err)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	if err := ValidatePassword(strings.Repeat("a", 7)); err == nil {
		t.Fatal("ValidatePassword accepted 7 characters")
	}
	if err := ValidatePassword(strings.Repeat("a", 8)); err != nil {
		t.Fatalf("ValidatePassword rejected 8 characters: %v", err)
	}
	if err := ValidatePassword(strings.Repeat("a", 1025)); err == nil {
		t.Fatal("ValidatePassword accepted more than 1024 characters")
	}
}
