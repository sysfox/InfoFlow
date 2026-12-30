package storage

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type memSettingsRepo struct {
	mu     sync.Mutex
	stored StoredSettings
}

func newMemSettingsRepo() *memSettingsRepo {
	return &memSettingsRepo{stored: DefaultStoredSettings()}
}

func (r *memSettingsRepo) Load(_ context.Context) (*StoredSettings, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := r.stored
	return &cp, nil
}

func (r *memSettingsRepo) Save(_ context.Context, s *StoredSettings) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.UpdatedAt = time.Now().UTC()
	if !s.UpdatedAt.After(r.stored.UpdatedAt) {
		s.UpdatedAt = r.stored.UpdatedAt.Add(time.Millisecond)
	}
	r.stored = *s
	return nil
}

func (r *memSettingsRepo) UpdatedAt(_ context.Context) (time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stored.UpdatedAt, nil
}

type staticUsageProvider struct {
	name  string
	count int64
}

func (p staticUsageProvider) Name() string { return p.name }
func (p staticUsageProvider) CountS3Objects(_ context.Context, _ string) (int64, error) {
	return p.count, nil
}

func boolPtr(b bool) *bool    { return &b }
func strPtr(s string) *string { return &s }

func TestDynamicManagerHotSwitchReadOnlyFallbackAndGuards(t *testing.T) {
	fake := newFakeS3Server()
	defer fake.close()

	repo := newMemSettingsRepo()
	mgr, err := NewDynamicManager(ManagerConfig{
		Repo:                 repo,
		LocalRoot:            t.TempDir(),
		SigningSecret:        "test-signing-secret",
		AllowPrivateEndpoint: true,
		PollInterval:         50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewDynamicManager: %v", err)
	}

	ctx := context.Background()
	if mgr.Mode() != BackendLocal || mgr.IsWriteS3() || mgr.HasReadableS3() {
		t.Fatalf("expected local mode initially")
	}

	// Write local object first.
	localRef, n, err := mgr.PutObject(ctx, "legacy-1.txt", strings.NewReader("local-data"), PutOptions{MaxBytes: 1024})
	if err != nil || localRef.Backend != BackendLocal || n != 10 {
		t.Fatalf("local PutObject = (%+v, %d, %v)", localRef, n, err)
	}

	// Enable S3 + EdgeOne Type A (runs live Probe against fakeS3Server!).
	adminID := uuid.New()
	pub, err := mgr.SaveSettings(ctx, SettingsInput{
		Enabled:         boolPtr(true),
		Provider:        strPtr(ProviderCOS),
		Endpoint:        strPtr(fake.srv.URL),
		Region:          strPtr("ap-guangzhou"),
		Bucket:          strPtr("bucket-a"),
		KeyPrefix:       strPtr("prod"),
		ForcePathStyle:  boolPtr(true),
		AccessKeyID:     strPtr("AKID12345678"),
		SecretAccessKey: strPtr("SKID87654321"),
		CDNBaseURL:      strPtr("https://cdn.example.com"),
		CDNAuthMode:     strPtr(CDNAuthModeEdgeOneTypeA),
		CDNAuthKey:      strPtr("edgeone-secret"),
	}, &adminID)
	if err != nil {
		t.Fatalf("SaveSettings enable: %v", err)
	}
	if !mgr.IsWriteS3() || !pub.AccessKeyIDConfigured || pub.AccessKeyIDMasked != "****5678" || pub.SecretAccessKeyMasked != "****4321" {
		t.Fatalf("unexpected public settings: %+v", pub)
	}

	// Write object to S3.
	s3Key, err := mgr.BuildKey(KeySpec{
		Domain:    DomainAttachments,
		Kind:      CategoryDocs,
		ScopeID:   uuid.NewString(),
		CreatedAt: time.Now().UTC(),
		ObjectID:  uuid.NewString(),
		Ext:       ".txt",
	})
	if err != nil || !strings.HasPrefix(s3Key, "prod/attachments/docs/") {
		t.Fatalf("BuildKey = (%q, %v)", s3Key, err)
	}
	s3Ref, _, err := mgr.PutObject(ctx, s3Key, strings.NewReader("s3-data"), PutOptions{ContentType: "text/plain", MaxBytes: 1024})
	if err != nil || s3Ref.Backend != BackendS3 || s3Ref.Bucket != "bucket-a" {
		t.Fatalf("s3 PutObject = (%+v, %v)", s3Ref, err)
	}

	// Blank secret preserves saved secret.
	pub2, err := mgr.SaveSettings(ctx, SettingsInput{
		AccessKeyID:     strPtr(""),
		SecretAccessKey: strPtr(""),
		CDNAuthKey:      strPtr(""),
	}, &adminID)
	if err != nil {
		t.Fatalf("SaveSettings blank secrets: %v", err)
	}
	if !pub2.AccessKeyIDConfigured || !pub2.SecretAccessKeyConfigured || !pub2.CDNAuthKeyConfigured {
		t.Fatalf("blank secrets must preserve existing credentials: %+v", pub2)
	}

	// Disable S3 writes: new writes go local, old S3 objects stay readable!
	if _, err := mgr.SaveSettings(ctx, SettingsInput{Enabled: boolPtr(false)}, &adminID); err != nil {
		t.Fatalf("SaveSettings disable: %v", err)
	}
	if mgr.IsWriteS3() || mgr.Mode() != BackendLocal {
		t.Fatalf("expected write mode back to local")
	}
	if !mgr.HasReadableS3() {
		t.Fatalf("expected saved S3 credentials to stay readable when disabled")
	}

	rc, err := mgr.OpenObject(ctx, s3Ref)
	if err != nil {
		t.Fatalf("OpenObject old S3 ref while disabled: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "s3-data" {
		t.Fatalf("old S3 body = %q, want s3-data", got)
	}

	// EdgeOne signing still works for historical S3 ref.
	signedURL, _, err := mgr.SignDownloadURL(ctx, s3Ref, PresignOptions{})
	if err != nil || !strings.HasPrefix(signedURL, "https://cdn.example.com/") || !strings.Contains(signedURL, "sign=") {
		t.Fatalf("SignDownloadURL = (%q, %v)", signedURL, err)
	}

	// Bucket mismatch returns ErrBucketMismatch.
	mismatchRef := s3Ref
	mismatchRef.Bucket = "older-bucket"
	if _, err := mgr.OpenObject(ctx, mismatchRef); !errors.Is(err, ErrBucketMismatch) {
		t.Fatalf("expected ErrBucketMismatch, got %v", err)
	}

	// Guard against clearing creds or changing bucket when UsageProvider reports S3 objects.
	mgr.RegisterUsageProvider(staticUsageProvider{name: "attachments", count: 3})
	usage, err := mgr.UsageSummary(ctx)
	if err != nil || usage["attachments"] != 3 {
		t.Fatalf("UsageSummary = (%+v, %v)", usage, err)
	}
	if _, err := mgr.SaveSettings(ctx, SettingsInput{ClearSecretKey: boolPtr(true)}, &adminID); !errors.Is(err, ErrS3ObjectsExist) {
		t.Fatalf("expected ErrS3ObjectsExist on clear secret, got %v", err)
	}
	if _, err := mgr.SaveSettings(ctx, SettingsInput{Bucket: strPtr("bucket-b")}, &adminID); !errors.Is(err, ErrS3ObjectsExist) {
		t.Fatalf("expected ErrS3ObjectsExist on bucket change, got %v", err)
	}
	// force=true overrides the guard.
	if _, err := mgr.SaveSettings(ctx, SettingsInput{Bucket: strPtr("bucket-b"), Force: boolPtr(true)}, &adminID); err != nil {
		t.Fatalf("expected force=true bucket change to succeed: %v", err)
	}

	// Legacy local object still readable.
	lrc, err := mgr.OpenObject(ctx, localRef)
	if err != nil {
		t.Fatalf("OpenObject local: %v", err)
	}
	lgot, _ := io.ReadAll(lrc)
	_ = lrc.Close()
	if string(lgot) != "local-data" {
		t.Fatalf("local body = %q, want local-data", lgot)
	}
}

func TestDynamicManagerPollLoopReloadsUpdatedAt(t *testing.T) {
	fake := newFakeS3Server()
	defer fake.close()

	repo := newMemSettingsRepo()
	mgr1, err := NewDynamicManager(ManagerConfig{
		Repo:                 repo,
		LocalRoot:            t.TempDir(),
		SigningSecret:        "shared-secret",
		AllowPrivateEndpoint: true,
		PollInterval:         25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("mgr1: %v", err)
	}
	mgr2, err := NewDynamicManager(ManagerConfig{
		Repo:                 repo,
		LocalRoot:            t.TempDir(),
		SigningSecret:        "shared-secret",
		AllowPrivateEndpoint: true,
		PollInterval:         25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("mgr2: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr2.StartSyncLoop(ctx)

	if _, err := mgr1.SaveSettings(ctx, SettingsInput{
		Enabled:         boolPtr(true),
		Provider:        strPtr(ProviderCOS),
		Endpoint:        strPtr(fake.srv.URL),
		Region:          strPtr("ap-guangzhou"),
		Bucket:          strPtr("sync-bucket"),
		ForcePathStyle:  boolPtr(true),
		AccessKeyID:     strPtr("ak"),
		SecretAccessKey: strPtr("sk"),
		CDNAuthMode:     strPtr(CDNAuthModePresignedS3),
	}, nil); err != nil {
		t.Fatalf("mgr1.SaveSettings: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mgr2.IsWriteS3() && mgr2.CurrentBucket() == "sync-bucket" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("mgr2 did not reload updated settings via poll loop (mode=%s bucket=%s)", mgr2.Mode(), mgr2.CurrentBucket())
}

func TestDynamicManagerConcurrentHotSwitch(t *testing.T) {
	fake := newFakeS3Server()
	defer fake.close()

	repo := newMemSettingsRepo()
	mgr, err := NewDynamicManager(ManagerConfig{
		Repo:                 repo,
		LocalRoot:            t.TempDir(),
		SigningSecret:        "race-secret",
		AllowPrivateEndpoint: true,
		SkipProbeOnSave:      true,
	})
	if err != nil {
		t.Fatalf("NewDynamicManager: %v", err)
	}
	ctx := context.Background()
	_, err = mgr.SaveSettings(ctx, SettingsInput{
		Enabled:         boolPtr(true),
		Provider:        strPtr(ProviderCOS),
		Endpoint:        strPtr(fake.srv.URL),
		Region:          strPtr("ap-guangzhou"),
		Bucket:          strPtr("race-bucket"),
		ForcePathStyle:  boolPtr(true),
		AccessKeyID:     strPtr("ak"),
		SecretAccessKey: strPtr("sk"),
		CDNAuthMode:     strPtr(CDNAuthModePresignedS3),
	}, nil)
	if err != nil {
		t.Fatalf("initial SaveSettings: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				key := "attachments/other/" + uuid.NewString() + ".bin"
				ref, _, err := mgr.PutObject(ctx, key, strings.NewReader("payload"), PutOptions{MaxBytes: 128})
				if err != nil {
					t.Errorf("worker %d put failed: %v", id, err)
					return
				}
				rc, err := mgr.OpenObject(ctx, ref)
				if err != nil {
					t.Errorf("worker %d open failed: %v", id, err)
					return
				}
				_, _ = io.ReadAll(rc)
				_ = rc.Close()
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 10; j++ {
			en := j%2 == 0
			_, _ = mgr.SaveSettings(ctx, SettingsInput{Enabled: &en}, nil)
		}
	}()
	wg.Wait()
}
