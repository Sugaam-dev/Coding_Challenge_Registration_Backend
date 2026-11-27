package tests

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pmrg/code-for-society/backend/internal/auth"
)

func TestArgon2idPasswordHashing(t *testing.T) {
	hash, err := auth.HashPassword("SuperSecureAdmin#2026")
	if err != nil {
		t.Fatalf("unexpected hash error: %v", err)
	}
	ok, err := auth.VerifyPassword("SuperSecureAdmin#2026", hash)
	if err != nil || !ok {
		t.Fatalf("expected password verification to succeed, ok=%v err=%v", ok, err)
	}
	okWrong, err := auth.VerifyPassword("WrongPassword123", hash)
	if err != nil || okWrong {
		t.Fatalf("expected wrong password verification to fail, ok=%v err=%v", okWrong, err)
	}
}

func TestJWTAccessTokenLifecycle(t *testing.T) {
	secret := "test-secret-key-at-least-32-characters-long"
	uid := uuid.New()
	sid := uuid.New()

	token, err := auth.IssueAccessToken(secret, 15*time.Minute, uid, "leader@example.com", auth.ActorParticipant, "participant", sid)
	if err != nil {
		t.Fatalf("issue token error: %v", err)
	}

	claims, err := auth.ParseAccessToken(secret, token)
	if err != nil {
		t.Fatalf("parse token error: %v", err)
	}
	if claims.UserID != uid.String() || claims.SessionID != sid.String() || claims.ActorType != auth.ActorParticipant {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	expiredToken, err := auth.IssueAccessToken(secret, -1*time.Minute, uid, "leader@example.com", auth.ActorParticipant, "participant", sid)
	if err != nil {
		t.Fatalf("issue expired token error: %v", err)
	}
	if _, err := auth.ParseAccessToken(secret, expiredToken); err == nil {
		t.Fatal("expected expired token to fail verification")
	}
}

func TestCSRFTokenHMACVerification(t *testing.T) {
	secret := "csrf-secret-key-at-least-32-characters-long"
	raw, _ := auth.GenerateSecureToken(16)
	if auth.VerifyCSRFToken(secret, raw+".tampered", raw+".tampered") {
		t.Fatal("expected tampered CSRF signature to fail")
	}
}
