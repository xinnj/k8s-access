package auth

import "testing"

func TestNewTokenIsRandom(t *testing.T) {
	first, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	second, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if first == "" || first == second {
		t.Fatalf("tokens are empty or identical: %q, %q", first, second)
	}
	if len(first) < 40 {
		t.Fatalf("token is too short: %q", first)
	}
}

func TestHashTokenIsDeterministicAndDistinct(t *testing.T) {
	if HashToken("one") != HashToken("one") {
		t.Fatal("HashToken is not deterministic")
	}
	if HashToken("one") == HashToken("two") {
		t.Fatal("different tokens hash to the same value")
	}
	if len(HashToken("one")) != 64 {
		t.Fatalf("HashToken length = %d, want 64 hex characters", len(HashToken("one")))
	}
}

func TestCSRFToken(t *testing.T) {
	first, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	second, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if !ConstantTimeEqual(first, first) {
		t.Fatal("ConstantTimeEqual rejected equal values")
	}
	if ConstantTimeEqual(first, second) {
		t.Fatal("ConstantTimeEqual accepted different values")
	}
}
