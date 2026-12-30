package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildCOSAuthHeaderVector(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	params := map[string]string{
		"large-image-detect": "1",
		"ci-process":         "sensitive-content-recognition",
		"biz-type":           "avatar_policy-1",
	}
	host := "demo-123.cos.ap-guangzhou.myqcloud.com"
	path := "/avatars/u1/a1.png"
	got := BuildCOSAuthHeader("AKIDtest", "SKtest", http.MethodGet, path, params, host, now)

	keyTime := fmt.Sprintf("%d;%d", now.Unix()-60, now.Unix()+300)
	wantParamList := "biz-type;ci-process;large-image-detect"
	wantParamStr := "biz-type=avatar_policy-1&ci-process=sensitive-content-recognition&large-image-detect=1"
	wantHTTP := "get\n" + path + "\n" + wantParamStr + "\nhost=" + cosURLEncode(host) + "\n"
	wantSTS := "sha1\n" + keyTime + "\n" + sha1Hex(wantHTTP) + "\n"
	wantSignKey := hmacSHA1Hex("SKtest", keyTime)
	wantSig := hmacSHA1Hex(wantSignKey, wantSTS)

	want := fmt.Sprintf(
		"q-sign-algorithm=sha1&q-ak=AKIDtest&q-sign-time=%s&q-key-time=%s&q-header-list=host&q-url-param-list=%s&q-signature=%s",
		keyTime, keyTime, wantParamList, wantSig,
	)
	if got != want {
		t.Fatalf("BuildCOSAuthHeader mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

func TestResolveCOSModerationTargetNoDuplicateBucket(t *testing.T) {
	qp := map[string]string{"ci-process": ciProcessSensitiveContent, "large-image-detect": "1"}

	// Standard regional endpoint prepends bucket.
	reqURL, uriPath, host, err := resolveCOSModerationTarget(
		"https://cos.ap-nanjing.myqcloud.com", "ap-nanjing", "mybucket-123", "avatars/a/b.png", false, qp,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if host != "mybucket-123.cos.ap-nanjing.myqcloud.com" || uriPath != "/avatars/a/b.png" {
		t.Fatalf("got host=%q uriPath=%q", host, uriPath)
	}
	if !strings.HasPrefix(reqURL, "https://mybucket-123.cos.ap-nanjing.myqcloud.com/avatars/a/b.png?") {
		t.Fatalf("unexpected reqURL: %q", reqURL)
	}

	// Endpoint already containing bucket must NOT duplicate prefix.
	_, _, host2, err := resolveCOSModerationTarget(
		"https://mybucket-123.cos.ap-nanjing.myqcloud.com", "ap-nanjing", "mybucket-123", "avatars/a/b.png", false, qp,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if host2 != "mybucket-123.cos.ap-nanjing.myqcloud.com" {
		t.Fatalf("duplicated bucket prefix: %q", host2)
	}
}

func TestCOSImageModerationOutcomesAndPolicies(t *testing.T) {
	var (
		mu       sync.Mutex
		respCode int
		respBody string
		lastAuth string
		lastQ    string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastAuth = r.Header.Get("Authorization")
		lastQ = r.URL.RawQuery
		code := respCode
		body := respBody
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	baseCfg := ciModerationConfig{
		Endpoint:             srv.URL,
		Region:               "ap-guangzhou",
		Bucket:               "bkt",
		ForcePathStyle:       true,
		AccessKeyID:          "ak",
		SecretAccessKey:      "sk",
		BizType:              "biz-1",
		BlockSuspect:         true,
		FailOpen:             false,
		Timeout:              2 * time.Second,
		AllowPrivateEndpoint: true,
	}

	setResp := func(code int, body string) {
		mu.Lock()
		respCode = code
		respBody = body
		mu.Unlock()
	}

	// Result=0: allowed.
	setResp(http.StatusOK, `<RecognitionResult><JobId>j0</JobId><Result>0</Result><Label>Normal</Label><Score>0</Score></RecognitionResult>`)
	res, err := callCOSImageModeration(context.Background(), baseCfg, "avatars/u1/a1.png")
	if err != nil || !res.Allowed || res.Result != 0 || res.JobID != "j0" {
		t.Fatalf("Result=0 got (%+v, %v)", res, err)
	}
	mu.Lock()
	if !strings.Contains(lastAuth, "q-sign-algorithm=sha1") || !strings.Contains(lastQ, "biz-type=biz-1") {
		mu.Unlock()
		t.Fatalf("unexpected auth/query: auth=%q q=%q", lastAuth, lastQ)
	}
	mu.Unlock()

	// Result=1: rejected (422 CONTENT_MODERATION_REJECTED).
	setResp(http.StatusOK, `<RecognitionResult><JobId>j1</JobId><Result>1</Result><Label>Porn</Label><Score>99</Score></RecognitionResult>`)
	res, err = callCOSImageModeration(context.Background(), baseCfg, "avatars/u1/a1.png")
	if res.Allowed || !errors.Is(err, ErrModerationRejected) {
		t.Fatalf("Result=1 got (%+v, %v), want ErrModerationRejected", res, err)
	}

	// Result=2 with BlockSuspect=true: rejected.
	setResp(http.StatusOK, `<RecognitionResult><JobId>j2</JobId><Result>2</Result><Label>Ads</Label><Score>65</Score></RecognitionResult>`)
	res, err = callCOSImageModeration(context.Background(), baseCfg, "avatars/u1/a1.png")
	if res.Allowed || !errors.Is(err, ErrModerationRejected) {
		t.Fatalf("Result=2 block=true got (%+v, %v), want ErrModerationRejected", res, err)
	}

	// Result=2 with BlockSuspect=false: allowed.
	allowSuspect := baseCfg
	allowSuspect.BlockSuspect = false
	res, err = callCOSImageModeration(context.Background(), allowSuspect, "avatars/u1/a1.png")
	if err != nil || !res.Allowed || res.Result != 2 {
		t.Fatalf("Result=2 block=false got (%+v, %v)", res, err)
	}

	// <Error> XML with FailOpen=false: 503 MODERATION_UNAVAILABLE.
	setResp(http.StatusForbidden, `<Error><Code>AccessDenied</Code><Message>CI disabled</Message></Error>`)
	res, err = callCOSImageModeration(context.Background(), baseCfg, "avatars/u1/a1.png")
	if res.Allowed || !errors.Is(err, ErrModerationUnavailable) {
		t.Fatalf("Error fail-closed got (%+v, %v), want ErrModerationUnavailable", res, err)
	}

	// <Error> XML with FailOpen=true: allowed & skipped.
	failOpen := baseCfg
	failOpen.FailOpen = true
	res, err = callCOSImageModeration(context.Background(), failOpen, "avatars/u1/a1.png")
	if err != nil || !res.Allowed || !res.Skipped {
		t.Fatalf("Error fail-open got (%+v, %v)", res, err)
	}

	// Oversized (>1 MiB) body capped safely.
	setResp(http.StatusOK, "<RecognitionResult>"+strings.Repeat("a", maxModerationBodyBytes+10)+"</RecognitionResult>")
	res, err = callCOSImageModeration(context.Background(), baseCfg, "avatars/u1/a1.png")
	if res.Allowed || !errors.Is(err, ErrModerationUnavailable) {
		t.Fatalf("oversized XML got (%+v, %v), want ErrModerationUnavailable", res, err)
	}
}

func TestTestModerationUploads32x32PNGAndCleansUp(t *testing.T) {
	fake := newFakeS3Server()
	defer fake.close()

	var (
		mu             sync.Mutex
		ciCalled       bool
		uploadedDimsOK bool
		probeKeySeen   string
		ciResult       = `<RecognitionResult><JobId>probe-1</JobId><Result>0</Result><Label>Normal</Label><Score>0</Score></RecognitionResult>`
		ciStatus       = http.StatusOK
	)

	// Wrap fakeS3Server to intercept CI GET requests while delegating PUT/DELETE.
	combined := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ci-process") == ciProcessSensitiveContent {
			key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/"), "mod-bucket/")
			fake.mu.Lock()
			obj, ok := fake.objects[key]
			fake.mu.Unlock()
			mu.Lock()
			ciCalled = true
			probeKeySeen = key
			if ok {
				if cfg, err := png.DecodeConfig(bytes.NewReader(obj.data)); err == nil && cfg.Width >= 20 && cfg.Height >= 20 {
					uploadedDimsOK = true
				}
			}
			code := ciStatus
			body := ciResult
			mu.Unlock()
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
			return
		}
		fake.handle(w, r)
	}))
	defer combined.Close()

	mgr, err := NewDynamicManager(ManagerConfig{
		Repo:                 newMemSettingsRepo(),
		LocalRoot:            t.TempDir(),
		SigningSecret:        "mod-test-secret",
		AllowPrivateEndpoint: true,
		SkipProbeOnSave:      true,
	})
	if err != nil {
		t.Fatalf("NewDynamicManager: %v", err)
	}
	intPtr := func(v int) *int { return &v }
	res, err := mgr.TestModeration(context.Background(), &SettingsInput{
		Enabled:              boolPtr(true),
		Provider:             strPtr(ProviderCOS),
		Endpoint:             strPtr(combined.URL),
		Region:               strPtr("ap-guangzhou"),
		Bucket:               strPtr("mod-bucket"),
		KeyPrefix:            strPtr("env"),
		ForcePathStyle:       boolPtr(true),
		AccessKeyID:          strPtr("ak"),
		SecretAccessKey:      strPtr("sk"),
		CDNAuthMode:          strPtr(CDNAuthModePresignedS3),
		ModerationEnabled:    boolPtr(true),
		ModerationFailOpen:   boolPtr(true), // TestModeration must still report real errors
		ModerationTimeoutSec: intPtr(5),
	})
	if err != nil || !res.OK || res.Result != 0 {
		t.Fatalf("TestModeration ok case = (%+v, %v)", res, err)
	}
	mu.Lock()
	if !ciCalled || !uploadedDimsOK || !strings.HasPrefix(probeKeySeen, "env/__infoflow_probe__/moderation-") {
		mu.Unlock()
		t.Fatalf("unexpected probe state: ciCalled=%v dimsOK=%v key=%q", ciCalled, uploadedDimsOK, probeKeySeen)
	}
	keyToCheck := probeKeySeen
	mu.Unlock()

	fake.mu.Lock()
	_, stillExists := fake.objects[keyToCheck]
	fake.mu.Unlock()
	if stillExists {
		t.Fatalf("probe object %q must be deleted after TestModeration", keyToCheck)
	}

	// Failure path must still return OK=false (even with fail_open=true) and delete probe object.
	mu.Lock()
	ciStatus = http.StatusForbidden
	ciResult = `<Error><Code>AccessDenied</Code><Message>not enabled</Message></Error>`
	mu.Unlock()
	failRes, err := mgr.TestModeration(context.Background(), &SettingsInput{
		Enabled:              boolPtr(true),
		Provider:             strPtr(ProviderCOS),
		Endpoint:             strPtr(combined.URL),
		Region:               strPtr("ap-guangzhou"),
		Bucket:               strPtr("mod-bucket"),
		ForcePathStyle:       boolPtr(true),
		AccessKeyID:          strPtr("ak"),
		SecretAccessKey:      strPtr("sk"),
		CDNAuthMode:          strPtr(CDNAuthModePresignedS3),
		ModerationEnabled:    boolPtr(true),
		ModerationFailOpen:   boolPtr(true),
		ModerationTimeoutSec: intPtr(5),
	})
	if err != nil || failRes.OK || failRes.Error == "" {
		t.Fatalf("TestModeration failure case = (%+v, %v), want OK=false", failRes, err)
	}
	fake.mu.Lock()
	remaining := len(fake.objects)
	fake.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected all probe objects cleaned up on failure, found %d", remaining)
	}
}

func TestModerationSettingsValidationAndEnabledFlag(t *testing.T) {
	// Reject moderation_enabled=true when provider != cos.
	s := DefaultStoredSettings()
	s.Provider = ProviderS3
	s.ModerationEnabled = true
	if err := validateStoredSettings(&s, "ak", "sk", "", true); err == nil {
		t.Fatal("expected error when moderation_enabled=true and provider=s3")
	}

	// Reject invalid moderation_biz_type.
	s = DefaultStoredSettings()
	s.ModerationBizType = "bad biz/type!"
	if err := validateStoredSettings(&s, "ak", "sk", "", true); err == nil {
		t.Fatal("expected error for invalid moderation_biz_type")
	}

	// Reject moderation_timeout_sec outside [1, 30].
	s = DefaultStoredSettings()
	s.ModerationTimeoutSec = 0
	if err := validateStoredSettings(&s, "ak", "sk", "", true); err == nil {
		t.Fatal("expected error for moderation_timeout_sec=0")
	}
	s.ModerationTimeoutSec = 31
	if err := validateStoredSettings(&s, "ak", "sk", "", true); err == nil {
		t.Fatal("expected error for moderation_timeout_sec=31")
	}

	// Manager ModerationEnabled requires writeEnabled && provider==cos && moderation_enabled.
	fake := newFakeS3Server()
	defer fake.close()
	mgr, err := NewDynamicManager(ManagerConfig{
		Repo:                 newMemSettingsRepo(),
		LocalRoot:            t.TempDir(),
		SigningSecret:        "sec",
		AllowPrivateEndpoint: true,
		SkipProbeOnSave:      true,
	})
	if err != nil {
		t.Fatalf("NewDynamicManager: %v", err)
	}
	if mgr.ModerationEnabled() {
		t.Fatal("expected ModerationEnabled() == false initially")
	}
	_, err = mgr.SaveSettings(context.Background(), SettingsInput{
		Enabled:           boolPtr(true),
		Provider:          strPtr(ProviderCOS),
		Endpoint:          strPtr(fake.srv.URL),
		Region:            strPtr("ap-guangzhou"),
		Bucket:            strPtr("bkt"),
		ForcePathStyle:    boolPtr(true),
		AccessKeyID:       strPtr("ak"),
		SecretAccessKey:   strPtr("sk"),
		CDNAuthMode:       strPtr(CDNAuthModePresignedS3),
		ModerationEnabled: boolPtr(true),
	}, nil)
	if err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if !mgr.ModerationEnabled() {
		t.Fatal("expected ModerationEnabled() == true when COS write enabled")
	}
	// Turning enabled=false disables moderation even though setting remains saved.
	_, err = mgr.SaveSettings(context.Background(), SettingsInput{Enabled: boolPtr(false)}, nil)
	if err != nil {
		t.Fatalf("SaveSettings disable: %v", err)
	}
	if mgr.ModerationEnabled() {
		t.Fatal("expected ModerationEnabled() == false when writeEnabled is false")
	}
}
