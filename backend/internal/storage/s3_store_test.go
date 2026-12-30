package storage

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeS3Obj struct {
	data        []byte
	contentType string
	disposition string
	etag        string
}

type fakeS3Server struct {
	mu          sync.Mutex
	objects     map[string]fakeS3Obj
	multiparts  map[string]map[int32][]byte
	lastHeaders http.Header
	nextMPID    int
	srv         *httptest.Server
}

func newFakeS3Server() *fakeS3Server {
	f := &fakeS3Server{
		objects:    make(map[string]fakeS3Obj),
		multiparts: make(map[string]map[int32][]byte),
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	return f
}

func (f *fakeS3Server) close() {
	f.srv.Close()
}

func (f *fakeS3Server) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.lastHeaders = r.Header.Clone()
	f.mu.Unlock()

	path := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.SplitN(path, "/", 2)
	bucket := parts[0]
	key := ""
	if len(parts) == 2 {
		key = parts[1]
	}

	if bucket == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	// HeadBucket
	if key == "" && r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	// ListObjectsV2
	if key == "" && r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
		prefix := r.URL.Query().Get("prefix")
		type content struct {
			Key  string `xml:"Key"`
			Size int    `xml:"Size"`
		}
		type resp struct {
			XMLName     xml.Name  `xml:"ListBucketResult"`
			IsTruncated bool      `xml:"IsTruncated"`
			Contents    []content `xml:"Contents"`
		}
		var res resp
		f.mu.Lock()
		for k, obj := range f.objects {
			if strings.HasPrefix(k, prefix) {
				res.Contents = append(res.Contents, content{Key: k, Size: len(obj.data)})
			}
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		_ = xml.NewEncoder(w).Encode(res)
		return
	}

	// Batch DeleteObjects
	if key == "" && r.Method == http.MethodPost && r.URL.Query().Has("delete") {
		body, _ := io.ReadAll(r.Body)
		type obj struct {
			Key string `xml:"Key"`
		}
		type delReq struct {
			Objects []obj `xml:"Object"`
		}
		var req delReq
		_ = xml.Unmarshal(body, &req)
		f.mu.Lock()
		for _, o := range req.Objects {
			delete(f.objects, o.Key)
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<DeleteResult></DeleteResult>`)
		return
	}

	// Multipart create
	if r.Method == http.MethodPost && r.URL.Query().Has("uploads") {
		f.mu.Lock()
		f.nextMPID++
		id := fmt.Sprintf("mp-%d", f.nextMPID)
		f.multiparts[id] = make(map[int32][]byte)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprintf(w, `<InitiateMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, bucket, key, id)
		return
	}

	// Multipart upload part
	if r.Method == http.MethodPut && r.URL.Query().Get("uploadId") != "" && r.URL.Query().Get("partNumber") != "" {
		uid := r.URL.Query().Get("uploadId")
		pn, _ := strconv.Atoi(r.URL.Query().Get("partNumber"))
		data, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		if _, ok := f.multiparts[uid]; ok {
			f.multiparts[uid][int32(pn)] = data
		}
		f.mu.Unlock()
		w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, pn))
		w.WriteHeader(http.StatusOK)
		return
	}

	// Multipart complete
	if r.Method == http.MethodPost && r.URL.Query().Get("uploadId") != "" {
		uid := r.URL.Query().Get("uploadId")
		body, _ := io.ReadAll(r.Body)
		type part struct {
			PartNumber int32  `xml:"PartNumber"`
			ETag       string `xml:"ETag"`
		}
		type req struct {
			Parts []part `xml:"Part"`
		}
		var cm req
		_ = xml.Unmarshal(body, &cm)
		var buf bytes.Buffer
		f.mu.Lock()
		mp := f.multiparts[uid]
		for _, p := range cm.Parts {
			buf.Write(mp[p.PartNumber])
		}
		f.objects[key] = fakeS3Obj{data: buf.Bytes(), etag: "mp-etag"}
		delete(f.multiparts, uid)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprintf(w, `<CompleteMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><ETag>"mp-etag"</ETag></CompleteMultipartUploadResult>`, bucket, key)
		return
	}

	// Multipart abort
	if r.Method == http.MethodDelete && r.URL.Query().Get("uploadId") != "" {
		uid := r.URL.Query().Get("uploadId")
		f.mu.Lock()
		delete(f.multiparts, uid)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}

	switch r.Method {
	case http.MethodPut:
		data, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.objects[key] = fakeS3Obj{
			data:        data,
			contentType: r.Header.Get("Content-Type"),
			disposition: r.Header.Get("Content-Disposition"),
			etag:        "etag-put",
		}
		f.mu.Unlock()
		w.Header().Set("ETag", `"etag-put"`)
		w.WriteHeader(http.StatusOK)

	case http.MethodHead:
		f.mu.Lock()
		obj, ok := f.objects[key]
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
		if obj.contentType != "" {
			w.Header().Set("Content-Type", obj.contentType)
		}
		w.Header().Set("ETag", `"`+obj.etag+`"`)
		w.WriteHeader(http.StatusOK)

	case http.MethodGet:
		f.mu.Lock()
		obj, ok := f.objects[key]
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if obj.contentType != "" {
			w.Header().Set("Content-Type", obj.contentType)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
		_, _ = w.Write(obj.data)

	case http.MethodDelete:
		f.mu.Lock()
		delete(f.objects, key)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestS3StoreOperationsAndNoAutoCRC32(t *testing.T) {
	fake := newFakeS3Server()
	defer fake.close()

	store, err := NewS3Store(S3Config{
		Provider:             ProviderCOS,
		Endpoint:             fake.srv.URL,
		Region:               "ap-guangzhou",
		Bucket:               "test-bucket",
		ForcePathStyle:       true,
		AccessKeyID:          "test-ak",
		SecretAccessKey:      "test-sk",
		AllowPrivateEndpoint: true,
	})
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}

	ctx := context.Background()
	key := "attachments/other/ws/2026/12/a.svg"

	n, err := store.Put(ctx, key, strings.NewReader("<svg/>"), PutOptions{
		ContentType:        "application/octet-stream",
		ContentDisposition: `attachment; filename="a.svg"`,
		MaxBytes:           1024,
	})
	if err != nil || n != 6 {
		t.Fatalf("Put = (%d, %v), want (6, nil)", n, err)
	}

	// Verify automatic CRC32 checksum headers are NOT added.
	fake.mu.Lock()
	crcHeader := fake.lastHeaders.Get("X-Amz-Checksum-Crc32")
	fake.mu.Unlock()
	if crcHeader != "" {
		t.Fatalf("expected no automatic X-Amz-Checksum-Crc32 header, got %q", crcHeader)
	}

	head, err := store.Head(ctx, key)
	if err != nil || head.SizeBytes != 6 || head.ETag != "etag-put" {
		t.Fatalf("Head = (%+v, %v)", head, err)
	}

	rc, err := store.Open(ctx, key)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "<svg/>" {
		t.Fatalf("Open body = %q, want <svg/>", got)
	}

	// Presign PUT/GET should not include CRC32 checksum query params.
	putURL, _, err := store.PresignPut(ctx, key, PresignOptions{
		TTL:           5 * time.Minute,
		ContentType:   "application/octet-stream",
		ContentLength: 100,
	})
	if err != nil {
		t.Fatalf("PresignPut: %v", err)
	}
	parsedPut, err := url.Parse(putURL)
	if err != nil {
		t.Fatalf("parse putURL: %v", err)
	}
	if strings.Contains(strings.ToLower(parsedPut.RawQuery), "x-amz-checksum-crc32") ||
		strings.Contains(strings.ToLower(parsedPut.RawQuery), "x-amz-sdk-checksum-algorithm") {
		t.Fatalf("PresignPut URL must not force CRC32 checksum query params: %s", putURL)
	}

	getURL, _, err := store.PresignGet(ctx, key, PresignOptions{
		TTL:                5 * time.Minute,
		ContentDisposition: `attachment; filename="a.svg"`,
	})
	if err != nil || !strings.Contains(getURL, "response-content-disposition") {
		t.Fatalf("PresignGet = (%q, %v)", getURL, err)
	}

	// Multipart upload roundtrip.
	mpKey := "compute/bundles/ws/2026/12/b.tar.gz"
	uid, err := store.CreateMultipartUpload(ctx, mpKey, PresignOptions{ContentType: "application/octet-stream"})
	if err != nil || uid == "" {
		t.Fatalf("CreateMultipartUpload = (%q, %v)", uid, err)
	}
	partURL, err := store.PresignUploadPart(ctx, mpKey, uid, 1, 5*time.Minute)
	if err != nil || !strings.Contains(partURL, "uploadId="+uid) {
		t.Fatalf("PresignUploadPart = (%q, %v)", partURL, err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, partURL, strings.NewReader("chunk-1"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload part: %v", err)
	}
	etag := resp.Header.Get("ETag")
	_ = resp.Body.Close()

	if err := store.CompleteMultipartUpload(ctx, mpKey, uid, []CompletedPart{{PartNumber: 1, ETag: etag}}); err != nil {
		t.Fatalf("CompleteMultipartUpload: %v", err)
	}
	mpHead, err := store.Head(ctx, mpKey)
	if err != nil || mpHead.SizeBytes != 7 {
		t.Fatalf("Head multipart = (%+v, %v)", mpHead, err)
	}

	// DeletePrefix
	_, _ = store.Put(ctx, "compute/outputs/ws/2026/12/j1/a.txt", strings.NewReader("1"), PutOptions{})
	_, _ = store.Put(ctx, "compute/outputs/ws/2026/12/j1/sub/b.txt", strings.NewReader("2"), PutOptions{})
	deleted, err := store.DeletePrefix(ctx, "compute/outputs/ws/2026/12/j1/")
	if err != nil || deleted != 2 {
		t.Fatalf("DeletePrefix = (%d, %v), want (2, nil)", deleted, err)
	}

	// NotFound maps to ErrObjectNotFound
	if _, err := store.Head(ctx, "missing/key"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound, got %v", err)
	}

	// Probe succeeds
	reach, phd, err := store.Probe(ctx, "env")
	if err != nil || !reach || !phd {
		t.Fatalf("Probe = (%v, %v, %v)", reach, phd, err)
	}
}
