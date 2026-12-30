package storage

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type memMigrationStore struct {
	mu       sync.Mutex
	records  []LocalAttachmentRecord
	migrated map[uuid.UUID]struct {
		bucket   string
		key      string
		category string
	}
}

func (s *memMigrationStore) ListLocalAttachments(_ context.Context, limit int, afterID *uuid.UUID) ([]LocalAttachmentRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := 0
	if afterID != nil {
		start = len(s.records)
		for i, r := range s.records {
			if r.ID == *afterID {
				start = i + 1
				break
			}
		}
	}
	end := start + limit
	if end > len(s.records) {
		end = len(s.records)
	}
	if start >= len(s.records) {
		return nil, nil
	}
	out := make([]LocalAttachmentRecord, end-start)
	copy(out, s.records[start:end])
	return out, nil
}

func (s *memMigrationStore) MarkAttachmentMigrated(_ context.Context, id uuid.UUID, bucket, key, category string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.migrated[id] = struct {
		bucket   string
		key      string
		category string
	}{bucket: bucket, key: key, category: category}
	return nil
}

func TestMigrateLocalAttachments(t *testing.T) {
	fake := newFakeS3Server()
	defer fake.close()

	localDir := t.TempDir()
	local, err := NewLocalDiskStore(localDir)
	if err != nil {
		t.Fatalf("NewLocalDiskStore: %v", err)
	}
	ctx := context.Background()

	id1 := uuid.New()
	id2 := uuid.New()
	wsID := uuid.New()
	_, err = local.Put(ctx, id1.String()+".png", strings.NewReader("png-bytes"), 1024)
	if err != nil {
		t.Fatalf("local.Put: %v", err)
	}
	_, err = local.Put(ctx, id2.String()+".svg", strings.NewReader("<svg/>"), 1024)
	if err != nil {
		t.Fatalf("local.Put svg: %v", err)
	}

	mgr, err := NewDynamicManager(ManagerConfig{
		Repo:                 newMemSettingsRepo(),
		LocalRoot:            localDir,
		SigningSecret:        "mig-secret",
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
		Bucket:          strPtr("mig-bucket"),
		ForcePathStyle:  boolPtr(true),
		AccessKeyID:     strPtr("ak"),
		SecretAccessKey: strPtr("sk"),
		CDNAuthMode:     strPtr(CDNAuthModePresignedS3),
	}, nil); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	store := &memMigrationStore{
		records: []LocalAttachmentRecord{
			{ID: id1, WorkspaceID: wsID, Filename: "shot.png", ContentType: "image/png", SizeBytes: 9, StorageKey: id1.String() + ".png", CreatedAt: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)},
			{ID: id2, WorkspaceID: wsID, Filename: "xss.svg", ContentType: "image/svg+xml", SizeBytes: 6, StorageKey: id2.String() + ".svg", CreatedAt: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)},
		},
		migrated: make(map[uuid.UUID]struct {
			bucket   string
			key      string
			category string
		}),
	}

	// Dry run uploads nothing.
	dry, err := MigrateLocalAttachments(ctx, mgr, local, store, MigrateOptions{DryRun: true, Concurrency: 2})
	if err != nil || dry.Total != 2 || dry.Skipped != 2 || dry.Migrated != 0 || len(store.migrated) != 0 {
		t.Fatalf("dry run report = (%+v, %v), migrated=%d", dry, err, len(store.migrated))
	}

	// Real migration keeps local files by default.
	rep, err := MigrateLocalAttachments(ctx, mgr, local, store, MigrateOptions{DeleteLocal: false, Concurrency: 2})
	if err != nil || rep.Total != 2 || rep.Migrated != 2 || rep.Failed != 0 {
		t.Fatalf("real run report = (%+v, %v)", rep, err)
	}
	if store.migrated[id1].category != CategoryImages {
		t.Fatalf("expected png in images, got %q", store.migrated[id1].category)
	}
	if store.migrated[id2].category != CategoryOther {
		t.Fatalf("expected svg forced to other, got %q", store.migrated[id2].category)
	}
	rc, err := local.Open(ctx, id1.String()+".png")
	if err != nil {
		t.Fatalf("expected local file preserved when DeleteLocal=false: %v", err)
	}
	_ = rc.Close()

	// Verify active markup headers in fake S3.
	fake.mu.Lock()
	svgObj := fake.objects[store.migrated[id2].key]
	fake.mu.Unlock()
	if svgObj.contentType != "application/octet-stream" || !strings.HasPrefix(svgObj.disposition, "attachment") {
		t.Fatalf("unexpected svg headers in S3: ct=%q disp=%q", svgObj.contentType, svgObj.disposition)
	}
}
