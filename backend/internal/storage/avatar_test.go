package storage

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestBuildKeyAvatars(t *testing.T) {
	userID := "11111111-1111-1111-1111-111111111111"
	avatarID := "22222222-2222-2222-2222-222222222222"

	key, err := BuildKey("", KeySpec{
		Domain:   DomainAvatars,
		ScopeID:  strings.ToUpper(userID),
		ObjectID: avatarID,
		Ext:      ".png",
	})
	if err != nil {
		t.Fatalf("BuildKey avatar: %v", err)
	}
	want := "avatars/" + userID + "/" + avatarID + ".png"
	if key != want {
		t.Fatalf("got %q, want %q", key, want)
	}
	if strings.Contains(key, "business/") {
		t.Fatalf("avatar key must not contain business/: %q", key)
	}

	prefixed, err := BuildKey("/prod/", KeySpec{
		Domain:   DomainAvatars,
		ScopeID:  userID,
		ObjectID: avatarID,
		Ext:      ".jpg",
	})
	if err != nil {
		t.Fatalf("BuildKey prefixed avatar: %v", err)
	}
	if prefixed != "prod/avatars/"+userID+"/"+avatarID+".jpg" {
		t.Fatalf("unexpected prefixed key: %q", prefixed)
	}

	if _, err := BuildKey("", KeySpec{Domain: DomainAvatars, ScopeID: "bad", ObjectID: avatarID, Ext: ".png"}); err == nil {
		t.Fatal("expected error for invalid user UUID")
	}
	if _, err := BuildKey("", KeySpec{Domain: DomainAvatars, ScopeID: userID, ObjectID: "bad", Ext: ".png"}); err == nil {
		t.Fatal("expected error for invalid avatar UUID")
	}
	if _, err := BuildKey("", KeySpec{Domain: DomainAvatars, ScopeID: userID, ObjectID: avatarID, Ext: ".p!ng"}); err == nil {
		t.Fatal("expected error for invalid extension")
	}
}

func TestSignAndVerifyAvatar(t *testing.T) {
	secret := "avatar-test-secret"
	userID := uuid.NewString()
	key1 := "avatars/" + userID + "/" + uuid.NewString() + ".png"
	key2 := "avatars/" + userID + "/" + uuid.NewString() + ".png"

	exp := time.Now().UTC().Add(LocalAvatarURLTTL).Unix()
	sig := SignAvatar(secret, userID, key1, exp)
	if !VerifyAvatar(secret, userID, key1, exp, sig) {
		t.Fatal("expected valid avatar signature")
	}
	// Rotating the key must immediately invalidate old signature.
	if VerifyAvatar(secret, userID, key2, exp, sig) {
		t.Fatal("expected old signature to fail after key rotation")
	}
	// Wrong secret, expired timestamp, tampered signature must fail.
	if VerifyAvatar("wrong", userID, key1, exp, sig) {
		t.Fatal("expected wrong secret to fail")
	}
	past := time.Now().UTC().Add(-time.Minute).Unix()
	pastSig := SignAvatar(secret, userID, key1, past)
	if VerifyAvatar(secret, userID, key1, past, pastSig) {
		t.Fatal("expected expired signature to fail")
	}
	if VerifyAvatar(secret, userID, key1, exp, sig+"00") {
		t.Fatal("expected tampered signature to fail")
	}
	// Must not collide with SignAttachment even on identical inputs.
	if sig == SignAttachment(secret, userID, key1, exp) {
		t.Fatal("avatar signature must be domain-separated from attachment signature")
	}
}

func TestResolveAvatarURL(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	secret := "resolve-secret"

	// Unset returns empty.
	if got := ResolveAvatarURL(ctx, nil, secret, userID, "", "", "", ""); got != "" {
		t.Fatalf("expected empty for unset avatar, got %q", got)
	}
	if got := ResolveAvatarURL(ctx, nil, secret, uuid.Nil, BackendLocal, "", "avatars/a/b.png", "image/png"); got != "" {
		t.Fatalf("expected empty for nil userID, got %q", got)
	}

	// Local returns signed relative API path valid with VerifyAvatar.
	localKey := "avatars/" + userID.String() + "/" + uuid.NewString() + ".png"
	localURL := ResolveAvatarURL(ctx, nil, secret, userID, BackendLocal, "", localKey, "image/png")
	prefix := "/api/v1/users/" + userID.String() + "/avatar?exp="
	if !strings.HasPrefix(localURL, prefix) {
		t.Fatalf("unexpected local avatar URL: %q", localURL)
	}
	if !strings.Contains(localURL, "&sig=") {
		t.Fatalf("missing sig query param: %q", localURL)
	}

	// S3 mode returns signed EdgeOne/COS URL and falls back to "" on bucket mismatch.
	fake := newFakeS3Server()
	defer fake.close()
	mgr, err := NewDynamicManager(ManagerConfig{
		Repo:                 newMemSettingsRepo(),
		LocalRoot:            t.TempDir(),
		SigningSecret:        secret,
		AllowPrivateEndpoint: true,
		SkipProbeOnSave:      true,
	})
	if err != nil {
		t.Fatalf("NewDynamicManager: %v", err)
	}
	if _, err := mgr.SaveSettings(ctx, SettingsInput{
		Enabled:         boolPtr(true),
		Provider:        strPtr(ProviderCOS),
		Endpoint:        strPtr(fake.srv.URL),
		Region:          strPtr("ap-guangzhou"),
		Bucket:          strPtr("avatar-bucket"),
		ForcePathStyle:  boolPtr(true),
		AccessKeyID:     strPtr("ak"),
		SecretAccessKey: strPtr("sk"),
		CDNBaseURL:      strPtr("https://cdn.example.com"),
		CDNAuthMode:     strPtr(CDNAuthModeEdgeOneTypeA),
		CDNAuthKey:      strPtr("edgekey"),
	}, nil); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	s3Key := "avatars/" + userID.String() + "/" + uuid.NewString() + ".png"
	s3URL := ResolveAvatarURL(ctx, mgr, secret, userID, BackendS3, "avatar-bucket", s3Key, "image/png")
	parsed, err := url.Parse(s3URL)
	if err != nil {
		t.Fatalf("parse S3 avatar URL %q: %v", s3URL, err)
	}
	if parsed.Scheme != "https" || parsed.Host != "cdn.example.com" || parsed.Path != "/"+s3Key {
		t.Fatalf("unexpected S3 avatar URL base: %q", s3URL)
	}
	if parsed.Query().Get("sign") == "" || parsed.Query().Get("response-content-disposition") != "inline" || parsed.Query().Get("response-content-type") != "image/png" {
		t.Fatalf("unexpected S3 avatar URL query: %q", s3URL)
	}

	// Bucket mismatch returns "" instead of propagating error.
	if got := ResolveAvatarURL(ctx, mgr, secret, userID, BackendS3, "other-bucket", s3Key, "image/png"); got != "" {
		t.Fatalf("expected empty URL on bucket mismatch, got %q", got)
	}
}
