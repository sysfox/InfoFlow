package compute

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/infoflow/infoflow/backend/internal/storage"
)

type fakeStorageService struct {
	mu                sync.Mutex
	writeS3           bool
	readableS3        bool
	bucket            string
	settings          storage.PublicSettings
	providers         []storage.UsageProvider
	objects           map[string][]byte
	presignOriginURL  string
	presignUploadURL  string
	signDownloadCalls int
	originGetCalls    int
	lastOriginOpts    storage.PresignOptions
	deletedKeys       []string
	deletedPrefixes   []string
}

func newFakeStorage(writeS3 bool) *fakeStorageService {
	return &fakeStorageService{
		writeS3:    writeS3,
		readableS3: true,
		bucket:     "test-bucket",
		settings: storage.PublicSettings{
			Enabled:               writeS3,
			Bucket:                "test-bucket",
			KeyPrefix:             "iflow",
			UploadURLTTLSec:       900,
			CDNURLTTLSec:          600,
			OutputArchiveEnabled:  true,
			OutputMaxArchiveMB:    100,
			OutputMaxArchiveFiles: 1000,
			RetentionDays:         30,
		},
		objects:          make(map[string][]byte),
		presignOriginURL: "https://cos-origin.example.com/signed-origin",
		presignUploadURL: "https://cos-origin.example.com/signed-put",
	}
}

func (f *fakeStorageService) RegisterUsageProvider(p storage.UsageProvider) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.providers = append(f.providers, p)
}

func (f *fakeStorageService) BuildKey(spec storage.KeySpec) (string, error) {
	return storage.BuildKey(f.settings.KeyPrefix, spec)
}

func (f *fakeStorageService) Mode() string {
	if f.IsWriteS3() {
		return storage.BackendS3
	}
	return storage.BackendLocal
}

func (f *fakeStorageService) IsWriteS3() bool               { return f.writeS3 }
func (f *fakeStorageService) HasReadableS3() bool           { return f.readableS3 }
func (f *fakeStorageService) CurrentBucket() string         { return f.bucket }
func (f *fakeStorageService) CurrentSettings() storage.PublicSettings { return f.settings }

func (f *fakeStorageService) PutObject(_ context.Context, key string, r io.Reader, _ storage.PutOptions) (storage.ObjectRef, int64, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return storage.ObjectRef{}, 0, err
	}
	f.mu.Lock()
	f.objects[key] = b
	f.mu.Unlock()
	return storage.ObjectRef{Backend: storage.BackendS3, Bucket: f.bucket, Key: key}, int64(len(b)), nil
}

func (f *fakeStorageService) OpenObject(_ context.Context, ref storage.ObjectRef) (io.ReadCloser, error) {
	f.mu.Lock()
	b, ok := f.objects[ref.Key]
	f.mu.Unlock()
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (f *fakeStorageService) HeadObject(_ context.Context, ref storage.ObjectRef) (storage.HeadResult, error) {
	f.mu.Lock()
	b, ok := f.objects[ref.Key]
	f.mu.Unlock()
	if !ok {
		return storage.HeadResult{}, storage.ErrObjectNotFound
	}
	return storage.HeadResult{SizeBytes: int64(len(b))}, nil
}

func (f *fakeStorageService) DeleteObject(_ context.Context, ref storage.ObjectRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedKeys = append(f.deletedKeys, ref.Key)
	delete(f.objects, ref.Key)
	return nil
}

func (f *fakeStorageService) DeletePrefix(_ context.Context, refPrefix storage.ObjectRef) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedPrefixes = append(f.deletedPrefixes, refPrefix.Key)
	count := 0
	for k := range f.objects {
		if strings.HasPrefix(k, refPrefix.Key) {
			delete(f.objects, k)
			count++
		}
	}
	return count, nil
}

func (f *fakeStorageService) PresignUpload(_ context.Context, key string, _ storage.PresignOptions) (string, time.Time, error) {
	return f.presignUploadURL + "?key=" + key, time.Now().UTC().Add(15 * time.Minute), nil
}

func (f *fakeStorageService) CreateMultipart(_ context.Context, _ string, _ storage.PresignOptions) (string, error) {
	return "mp-upload-1", nil
}

func (f *fakeStorageService) PresignUploadPart(_ context.Context, key, uploadID string, partNumber int32, _ time.Duration) (string, error) {
	return f.presignUploadURL + "?key=" + key + "&uploadId=" + uploadID, nil
}

func (f *fakeStorageService) CompleteMultipart(_ context.Context, _ string, _ string, _ []storage.CompletedPart) error {
	return nil
}

func (f *fakeStorageService) AbortMultipart(_ context.Context, _ string, _ string) error {
	return nil
}

func (f *fakeStorageService) SignDownloadURL(_ context.Context, ref storage.ObjectRef, _ storage.PresignOptions) (string, time.Time, error) {
	f.mu.Lock()
	f.signDownloadCalls++
	f.mu.Unlock()
	if ref.Bucket != "" && f.bucket != "" && ref.Bucket != f.bucket {
		return "", time.Time{}, storage.ErrBucketMismatch
	}
	return "https://cdn-edgeone.example.com/" + ref.Key, time.Now().UTC().Add(10 * time.Minute), nil
}

func (f *fakeStorageService) PresignOriginGet(_ context.Context, ref storage.ObjectRef, opts storage.PresignOptions) (string, time.Time, error) {
	f.mu.Lock()
	f.originGetCalls++
	f.lastOriginOpts = opts
	f.mu.Unlock()
	return f.presignOriginURL + "/" + ref.Key, time.Now().UTC().Add(10 * time.Minute), nil
}

func (f *fakeStorageService) TestConnection(_ context.Context, _ storage.SettingsInput) (*storage.TestResult, error) {
	return &storage.TestResult{OK: true}, nil
}

func (f *fakeStorageService) SaveSettings(_ context.Context, _ storage.SettingsInput, _ *uuid.UUID) (*storage.PublicSettings, error) {
	return &f.settings, nil
}

func (f *fakeStorageService) Reload(_ context.Context) error { return nil }

func (f *fakeStorageService) UsageSummary(_ context.Context) (map[string]int64, error) {
	return map[string]int64{}, nil
}

func (f *fakeStorageService) StartSyncLoop(_ context.Context) {}

func (f *fakeStorageService) ModerationEnabled() bool { return false }

func (f *fakeStorageService) ModerateImage(_ context.Context, _ storage.ObjectRef) (storage.ModerationResult, error) {
	return storage.ModerationResult{Allowed: true, Skipped: true}, nil
}

func (f *fakeStorageService) TestModeration(_ context.Context, _ *storage.SettingsInput) (*storage.ModerationTestResult, error) {
	return &storage.ModerationTestResult{OK: true}, nil
}

func withChiParams(r *http.Request, params map[string]string) *http.Request {
	rctx := chi.NewRouteContext()
	for k, v := range params {
		rctx.URLParams.Add(k, v)
	}
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

func TestWithStorageRegistersUsageProviders(t *testing.T) {
	fs := newFakeStorage(true)
	h := NewHandler(nil, nil, nil, Options{}).WithStorage(fs)
	if !h.storageReadyForWrite() || !h.storageReadyForRead() {
		t.Fatal("expected handler storage write/read ready")
	}
	names := make(map[string]bool)
	for _, p := range fs.providers {
		names[p.Name()] = true
		cnt, err := p.CountS3Objects(context.Background(), "test-bucket")
		if err != nil || cnt != 0 {
			t.Fatalf("expected (0, nil) when db is nil for %s, got (%d, %v)", p.Name(), cnt, err)
		}
	}
	if !names["compute_bundles"] || !names["compute_outputs"] {
		t.Fatalf("expected compute_bundles and compute_outputs providers, got %v", names)
	}
}

func TestCapabilitiesFingerprintIncludesS3Transfer(t *testing.T) {
	fpOld := capabilitiesNonVolatileFingerprint(node.ComputeCapabilities{S3Transfer: false})
	fpNew := capabilitiesNonVolatileFingerprint(node.ComputeCapabilities{S3Transfer: true})
	if fpOld == fpNew {
		t.Fatal("expected capabilities fingerprint to change when s3_transfer flips")
	}
}

func TestBundleHelpersValidation(t *testing.T) {
	validSHA := strings.Repeat("aB", 32)
	got, err := validateSHA256Hex(validSHA)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != strings.ToLower(validSHA) {
		t.Fatalf("expected lowercased sha256, got %q", got)
	}
	for _, bad := range []string{"", "1234", strings.Repeat("z", 64)} {
		if _, err := validateSHA256Hex(bad); err == nil {
			t.Fatalf("expected error for invalid sha256 %q", bad)
		}
	}
	if ct := safeBundleContentType(".zip", "application/octet-stream"); ct != "application/zip" {
		t.Fatalf("expected application/zip, got %q", ct)
	}
	if ct := safeBundleContentType(".tar.gz", "text/html"); ct != "application/gzip" {
		t.Fatalf("expected application/gzip, got %q", ct)
	}
	if ct := safeBundleContentType(".tgz", "application/octet-stream"); ct != "application/gzip" {
		t.Fatalf("expected application/gzip for .tgz, got %q", ct)
	}
	if ct := safeBundleContentType(".tar", "application/octet-stream"); ct != "application/x-tar" {
		t.Fatalf("expected application/x-tar, got %q", ct)
	}
	if ct := safeBundleContentType(".bin", "text/html"); ct != "application/octet-stream" {
		t.Fatalf("expected safe fallback content-type, got %q", ct)
	}
	respBytes, err := json.Marshal(InitS3BundleResponse{Mode: "single", ContentType: "application/zip"})
	if err != nil || !strings.Contains(string(respBytes), `"content_type":"application/zip"`) {
		t.Fatalf("expected InitS3BundleResponse to serialize content_type, got %s err=%v", string(respBytes), err)
	}
	if !strings.Contains(workspaceArtifactBytesSQL, "artifacts_storage_backend = 'node'") {
		t.Fatal("expected workspaceArtifactBytesSQL to exclude S3 archived artifacts from per-node quota")
	}
}

func TestAuthorizeJobNodePtrDeletedNode(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
	})

	wsID := uuid.New()
	ownerID := uuid.New()
	otherID := uuid.New()
	h := NewHandler(nil, nil, nil, Options{})
	job := JobDTO{
		ID:          uuid.New(),
		WorkspaceID: wsID,
		NodeID:      nil, // deleted node
		SubmittedBy: &ownerID,
	}

	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }

	// Guest denied
	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleGuest, nil }
	if _, err := h.authorizeJobNodePtr(context.Background(), wsID, job, ownerID, false); err == nil {
		t.Fatal("expected guest denied")
	}

	// Non-admin other member denied
	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleMember, nil }
	if _, err := h.authorizeJobNodePtr(context.Background(), wsID, job, otherID, false); err == nil {
		t.Fatal("expected non-owner member denied on deleted-node job")
	}

	// Submitter allowed (read)
	if _, err := h.authorizeJobNodePtr(context.Background(), wsID, job, ownerID, false); err != nil {
		t.Fatalf("expected submitter allowed on deleted-node job: %v", err)
	}

	// Submitter denied when requireAdmin=true
	if _, err := h.authorizeJobNodePtr(context.Background(), wsID, job, ownerID, true); err == nil {
		t.Fatal("expected non-admin denied when requireAdmin=true")
	}

	// Workspace admin allowed even for other member's deleted-node job
	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleAdmin, nil }
	if _, err := h.authorizeJobNodePtr(context.Background(), wsID, job, otherID, true); err != nil {
		t.Fatalf("expected workspace admin allowed: %v", err)
	}
}

func TestRedactJobForViewerClearsS3Fields(t *testing.T) {
	owner := uuid.New()
	viewer := uuid.New()
	job := JobDTO{
		SubmittedBy:            &owner,
		ArtifactsStorageBucket: "secret-bucket",
		ArtifactsStoragePrefix: "iflow/compute/outputs/...",
		ArtifactsArchiveError:  "secret error",
		ArtifactsManifest:      []ArtifactManifestEntry{{Path: "out.txt", SizeBytes: 12, MimeType: "text/plain"}},
	}
	redacted := RedactJobForViewer(job, viewer, false)
	if redacted.ArtifactsStorageBucket != "" || redacted.ArtifactsStoragePrefix != "" || redacted.ArtifactsArchiveError != "" || len(redacted.ArtifactsManifest) != 0 {
		t.Fatalf("expected S3 metadata redacted for non-admin other member, got %+v", redacted)
	}
}

func TestMaybeStartArtifactArchiveStateMachine(t *testing.T) {
	origSend := sendNodeEnvelopeFn
	t.Cleanup(func() { sendNodeEnvelopeFn = origSend })

	var sent []node.Envelope
	sendNodeEnvelopeFn = func(_ *Handler, _ uuid.UUID, env node.Envelope) error {
		sent = append(sent, env)
		return nil
	}

	wsID, nodeID, jobID, userID := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	// 1. S3 disabled -> none
	h := NewHandler(nil, nil, nil, Options{}).WithStorage(newFakeStorage(false))
	if st := h.maybeStartArtifactArchive(context.Background(), nodeID, wsID, jobID, &userID, "outputs", "task/1", nil, []ArtifactManifestEntry{{Path: "a.txt", SizeBytes: 10}}, false, true); st != "none" {
		t.Fatalf("expected none when writeS3=false, got %s", st)
	}

	// 2. Old agent without s3_transfer -> none
	fs := newFakeStorage(true)
	h = NewHandler(nil, nil, nil, Options{}).WithStorage(fs)
	if st := h.maybeStartArtifactArchive(context.Background(), nodeID, wsID, jobID, &userID, "outputs", "task/1", nil, []ArtifactManifestEntry{{Path: "a.txt", SizeBytes: 10}}, false, false); st != "none" {
		t.Fatalf("expected none when node lacks s3_transfer, got %s", st)
	}

	// 3. Truncated -> skipped_limit
	if st := h.maybeStartArtifactArchive(context.Background(), nodeID, wsID, jobID, &userID, "outputs", "task/1", nil, nil, true, true); st != "skipped_limit" {
		t.Fatalf("expected skipped_limit when truncated, got %s", st)
	}

	// 4. Exceeds max bytes -> skipped_limit
	fs.settings.OutputMaxArchiveMB = 1
	if st := h.maybeStartArtifactArchive(context.Background(), nodeID, wsID, jobID, &userID, "outputs", "task/1", nil, []ArtifactManifestEntry{{Path: "big.bin", SizeBytes: 2 << 20}}, false, true); st != "skipped_limit" {
		t.Fatalf("expected skipped_limit when exceeding max bytes, got %s", st)
	}

	// 5. Empty -> none
	fs.settings.OutputMaxArchiveMB = 100
	if st := h.maybeStartArtifactArchive(context.Background(), nodeID, wsID, jobID, &userID, "outputs", "task/1", nil, nil, false, true); st != "none" {
		t.Fatalf("expected none when no files, got %s", st)
	}

	// 6. 65 files -> 2 batches (64 + 1), active markup gets safe octet-stream + attachment
	manifest := make([]ArtifactManifestEntry, 0, 65)
	for i := 0; i < 65; i++ {
		name := "file.txt"
		mt := "text/plain"
		if i == 0 {
			name = "xss.svg"
			mt = "image/svg+xml"
		}
		manifest = append(manifest, ArtifactManifestEntry{
			Path:      "sub/" + string(rune('a'+(i%26))) + "-" + uuid.NewString()[:8] + "-" + name,
			SizeBytes: 42,
			MimeType:  mt,
		})
	}
	sent = nil
	st := h.maybeStartArtifactArchive(context.Background(), nodeID, wsID, jobID, &userID, "outputs", "task/1", nil, manifest, false, true)
	if st != "pending" {
		t.Fatalf("expected pending, got %s", st)
	}
	if len(sent) != 2 {
		t.Fatalf("expected 2 batches for 65 files, got %d", len(sent))
	}
	var cmd0 archiveBatchCommand
	if err := json.Unmarshal(sent[0].Payload, &cmd0); err != nil {
		t.Fatalf("decode batch 0: %v", err)
	}
	if cmd0.BatchIndex != 0 || cmd0.TotalBatches != 2 || len(cmd0.Files) != 64 {
		t.Fatalf("unexpected batch 0 header: %d/%d len=%d", cmd0.BatchIndex, cmd0.TotalBatches, len(cmd0.Files))
	}
	if cmd0.Files[0].ContentType != "application/octet-stream" || !strings.HasPrefix(cmd0.Files[0].ContentDisposition, "attachment") {
		t.Fatalf("expected .svg forced to application/octet-stream + attachment, got ct=%q cd=%q",
			cmd0.Files[0].ContentType, cmd0.Files[0].ContentDisposition)
	}
}

func TestVerifyArchivedManifest(t *testing.T) {
	fs := newFakeStorage(true)
	h := NewHandler(nil, nil, nil, Options{}).WithStorage(fs)
	prefix := "iflow/compute/outputs/ws/2026/12/job/"
	fs.objects[prefix+"a.txt"] = []byte("hello")
	fs.objects[prefix+"b.txt"] = []byte("world!")

	manifest := []ArtifactManifestEntry{
		{Path: "a.txt", SizeBytes: 5},
		{Path: "b.txt", SizeBytes: 6},
	}
	if err := h.verifyArchivedManifest(context.Background(), "test-bucket", prefix, manifest); err != nil {
		t.Fatalf("expected verify success: %v", err)
	}

	// Size mismatch fails
	manifestBadSize := []ArtifactManifestEntry{{Path: "a.txt", SizeBytes: 99}}
	if err := h.verifyArchivedManifest(context.Background(), "test-bucket", prefix, manifestBadSize); err == nil {
		t.Fatal("expected verify error on size mismatch")
	}

	// Missing object fails
	manifestMissing := []ArtifactManifestEntry{{Path: "missing.txt", SizeBytes: 1}}
	if err := h.verifyArchivedManifest(context.Background(), "test-bucket", prefix, manifestMissing); err == nil {
		t.Fatal("expected verify error on missing object")
	}

	// Sampling indices for >200 files stays bounded
	idx := selectVerifyIndices(500)
	if len(idx) == 0 || len(idx) > archiveSampleVerifyCount {
		t.Fatalf("expected bounded sample verify indices, got %d", len(idx))
	}
	full := selectVerifyIndices(200)
	if len(full) != 200 {
		t.Fatalf("expected full verify for 200 files, got %d", len(full))
	}
}

func TestS3ManifestListPreviewDownloadAndZip(t *testing.T) {
	origRole := getWorkspaceRoleFn
	origOwner := isInstanceOwnerFn
	origLoad := loadJobForArtifactFn
	origOnline := nodeIsOnlineFn
	origRPC := callNodeRPCFn
	t.Cleanup(func() {
		getWorkspaceRoleFn = origRole
		isInstanceOwnerFn = origOwner
		loadJobForArtifactFn = origLoad
		nodeIsOnlineFn = origOnline
		callNodeRPCFn = origRPC
	})

	wsID, jobID, userID := uuid.New(), uuid.New(), uuid.New()
	prefix := "iflow/compute/outputs/" + wsID.String() + "/2026/12/" + jobID.String() + "/"
	fs := newFakeStorage(false) // write disabled, read-only S3 still works!
	fs.objects[prefix+"summary.txt"] = []byte("ok\nresult=42\n")
	fs.objects[prefix+"plots/loss.png"] = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	fs.objects[prefix+"xss.svg"] = []byte("<svg onload=alert(1)></svg>")

	manifest := []ArtifactManifestEntry{
		{Path: "summary.txt", SizeBytes: int64(len(fs.objects[prefix+"summary.txt"])), MimeType: "text/plain"},
		{Path: "plots/loss.png", SizeBytes: int64(len(fs.objects[prefix+"plots/loss.png"])), MimeType: "image/png"},
		{Path: "xss.svg", SizeBytes: int64(len(fs.objects[prefix+"xss.svg"])), MimeType: "image/svg+xml"},
	}

	job := JobDTO{
		ID:                      jobID,
		WorkspaceID:             wsID,
		NodeID:                  nil, // deleted node!
		NodeNameSnapshot:        "gpu-node-1",
		SubmittedBy:             &userID,
		Status:                  "succeeded",
		ArtifactsStorageBackend: storage.BackendS3,
		ArtifactsStorageBucket:  "test-bucket",
		ArtifactsStoragePrefix:  prefix,
		ArtifactsArchiveStatus:  "archived",
		ArtifactsManifest:       manifest,
	}

	getWorkspaceRoleFn = func(_ context.Context, _ *db.Manager, _, _ uuid.UUID) (string, error) { return auth.RoleMember, nil }
	isInstanceOwnerFn = func(_ context.Context, _ *db.Manager, _ uuid.UUID) (bool, error) { return false, nil }
	loadJobForArtifactFn = func(_ *Handler, _ context.Context, _, _ uuid.UUID) (JobDTO, error) { return job, nil }
	nodeIsOnlineFn = func(_ *Handler, _ uuid.UUID) bool { return false }
	callNodeRPCFn = func(_ *Handler, _ context.Context, _ uuid.UUID, _ string, _ any, _ time.Duration) (node.RPCResponse, error) {
		return node.RPCResponse{}, errors.New("RPC must not be called for S3-archived jobs")
	}

	h := NewHandler(nil, nil, nil, Options{}).WithStorage(fs)
	ctxWithPrincipal := func(r *http.Request) *http.Request {
		r = withChiParams(r, map[string]string{"wsId": wsID.String(), "jobId": jobID.String()})
		return r.WithContext(auth.ContextWithPrincipal(r.Context(), auth.Principal{UserID: userID, AuthKind: auth.AuthCookie}))
	}

	// 1. ListArtifactsData (zero RPC, root + subdir)
	root, err := h.ListArtifactsData(context.Background(), wsID, jobID, userID, "")
	if err != nil {
		t.Fatalf("ListArtifactsData root error: %v", err)
	}
	if len(root.Entries) != 3 || !root.Entries[0].IsDir || root.Entries[0].Name != "plots" {
		t.Fatalf("unexpected root entries: %+v", root.Entries)
	}
	sub, err := h.ListArtifactsData(context.Background(), wsID, jobID, userID, "plots")
	if err != nil {
		t.Fatalf("ListArtifactsData subdir error: %v", err)
	}
	if len(sub.Entries) != 1 || sub.Entries[0].Path != "plots/loss.png" {
		t.Fatalf("unexpected subdir entries: %+v", sub.Entries)
	}

	// 2. PreviewArtifact image -> 302 to PresignOriginGet (NOT EdgeOne)
	rec := httptest.NewRecorder()
	req := ctxWithPrincipal(httptest.NewRequest(http.MethodGet, "/?path=plots/loss.png", nil))
	h.PreviewArtifact(rec, req)
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), fs.presignOriginURL) {
		t.Fatalf("expected 302 to PresignOriginGet, got %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if fs.signDownloadCalls != 0 {
		t.Fatalf("must NOT use EdgeOne SignDownloadURL for compute outputs, got %d calls", fs.signDownloadCalls)
	}

	// 3. PreviewArtifact text -> 200 with sandbox CSP
	rec = httptest.NewRecorder()
	req = ctxWithPrincipal(httptest.NewRequest(http.MethodGet, "/?path=summary.txt", nil))
	h.PreviewArtifact(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\nresult=42\n" {
		t.Fatalf("unexpected text preview: %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Security-Policy") != previewCSPHeader {
		t.Fatalf("expected sandbox CSP, got %q", rec.Header().Get("Content-Security-Policy"))
	}

	// 4. PreviewArtifact .svg -> 415
	rec = httptest.NewRecorder()
	req = ctxWithPrincipal(httptest.NewRequest(http.MethodGet, "/?path=xss.svg", nil))
	h.PreviewArtifact(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for svg preview, got %d", rec.Code)
	}

	// 5. ReadArtifactText -> works on S3
	txt, err := h.ReadArtifactText(context.Background(), wsID, jobID, userID, "summary.txt", 1024)
	if err != nil || txt != "ok\nresult=42\n" {
		t.Fatalf("ReadArtifactText failed: %q err=%v", txt, err)
	}

	// 6. DownloadArtifact -> 302 to PresignOriginGet with attachment disposition
	rec = httptest.NewRecorder()
	req = ctxWithPrincipal(httptest.NewRequest(http.MethodGet, "/?path=xss.svg", nil))
	h.DownloadArtifact(rec, req)
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), fs.presignOriginURL) {
		t.Fatalf("expected 302 to PresignOriginGet, got %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if !strings.HasPrefix(fs.lastOriginOpts.ContentDisposition, "attachment") {
		t.Fatalf("expected attachment Content-Disposition, got %q", fs.lastOriginOpts.ContentDisposition)
	}
	if fs.signDownloadCalls != 0 {
		t.Fatalf("must NOT use EdgeOne SignDownloadURL for compute download, got %d calls", fs.signDownloadCalls)
	}

	// 7. DownloadArtifactArchive -> valid streaming zip from COS
	rec = httptest.NewRecorder()
	req = ctxWithPrincipal(httptest.NewRequest(http.MethodGet, "/", nil))
	h.DownloadArtifactArchive(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("expected 200 application/zip, got %d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("invalid zip returned: %v", err)
	}
	if len(zr.File) != 3 {
		t.Fatalf("expected 3 files in zip, got %d", len(zr.File))
	}

	// 8. Non-archived deleted-node job returns 410 ARTIFACTS_UNAVAILABLE
	nodeJob := job
	nodeJob.ArtifactsStorageBackend = "node"
	if err := h.ensureArtifactsAvailable(nodeJob); err == nil {
		t.Fatal("expected error for deleted-node non-archived job")
	} else {
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusGone {
			t.Fatalf("expected 410 Gone, got %v", err)
		}
	}
}
