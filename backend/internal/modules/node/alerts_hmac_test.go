package node

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

func TestAlertWebhookHMACDomainSeparation(t *testing.T) {
	secret := "super-secret-instance-root-key-at-least-32-chars"
	wsA := uuid.New()
	wsB := uuid.New()
	body := []byte(`{"event_id":"1","severity":"critical"}`)

	sigA := signAlertWebhookBody(secret, wsA, body)
	sigB := signAlertWebhookBody(secret, wsB, body)

	rawMAC := hmac.New(sha256.New, []byte(secret))
	rawMAC.Write(body)
	rawSig := "sha256=" + hex.EncodeToString(rawMAC.Sum(nil))

	if sigA == rawSig {
		t.Fatal("webhook signature must not expose raw HMAC under INFOFLOW_SIGNING_SECRET")
	}
	if sigA == sigB {
		t.Fatal("webhook signatures must be isolated per workspace")
	}

	// Verify expected derivation formula
	kA := hmac.New(sha256.New, []byte(secret))
	kA.Write([]byte("infoflow:alert-webhook:v1:" + wsA.String()))
	wantMAC := hmac.New(sha256.New, kA.Sum(nil))
	wantMAC.Write(body)
	wantSig := "sha256=" + hex.EncodeToString(wantMAC.Sum(nil))
	if sigA != wantSig {
		t.Fatalf("sigA = %q, want %q", sigA, wantSig)
	}
}

func TestAlertWebhookClientDisablesRedirects(t *testing.T) {
	var redirected bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()

	client := newAlertWebhookClient(source.Client().Transport)
	resp, err := client.Post(source.URL, "application/json", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302 (redirect must not be followed)", resp.StatusCode)
	}
	if redirected {
		t.Fatal("webhook client followed redirect")
	}
}
