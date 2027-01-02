package httpx

import (
	"bytes"
	"container/list"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// IdempotencyKeyHeader is the HTTP header carrying a client-generated idempotency key.
	IdempotencyKeyHeader = "Idempotency-Key"
	// IdempotentReplayHeader is set to "true" on cached responses served from the idempotency store.
	IdempotentReplayHeader = "X-Idempotent-Replay"

	defaultIdempotencyMaxEntries = 1024
	defaultIdempotencyTTL        = 10 * time.Minute
	defaultIdempotencyMaxBytes   = 256 * 1024
	maxIdempotencyKeyLen         = 256
)

// IdempotencyConfig configures the bounded in-memory Idempotency-Key middleware.
type IdempotencyConfig struct {
	MaxEntries int
	TTL        time.Duration
	MaxBytes   int
	Now        func() time.Time
	// ScopeFunc optionally returns a caller identifier (e.g. authenticated user ID).
	// When nil or returning empty string, ClientIP(r) is used.
	ScopeFunc func(*http.Request) string
}

type idempotencyEntry struct {
	key         string
	inFlight    bool
	status      int
	contentType string
	body        []byte
	expiresAt   time.Time
}

// IdempotencyStore is a thread-safe bounded LRU/TTL store for HTTP idempotency responses.
type IdempotencyStore struct {
	mu         sync.Mutex
	maxEntries int
	ttl        time.Duration
	maxBytes   int
	now        func() time.Time
	scopeFunc  func(*http.Request) string
	items      map[string]*list.Element
	order      *list.List
}

// NewIdempotencyStore constructs a bounded IdempotencyStore with safe defaults.
func NewIdempotencyStore(cfg IdempotencyConfig) *IdempotencyStore {
	maxEntries := cfg.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultIdempotencyMaxEntries
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = defaultIdempotencyTTL
	}
	maxBytes := cfg.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultIdempotencyMaxBytes
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &IdempotencyStore{
		maxEntries: maxEntries,
		ttl:        ttl,
		maxBytes:   maxBytes,
		now:        now,
		scopeFunc:  cfg.ScopeFunc,
		items:      make(map[string]*list.Element, maxEntries),
		order:      list.New(),
	}
}

func (s *IdempotencyStore) evictExpiredLocked(now time.Time) {
	for el := s.order.Back(); el != nil; {
		prev := el.Prev()
		entry := el.Value.(*idempotencyEntry)
		if !entry.inFlight && now.After(entry.expiresAt) {
			delete(s.items, entry.key)
			s.order.Remove(el)
		}
		el = prev
	}
}

func (s *IdempotencyStore) evictOldestLocked() {
	for s.order.Len() >= s.maxEntries {
		el := s.order.Back()
		if el == nil {
			break
		}
		entry := el.Value.(*idempotencyEntry)
		if entry.inFlight {
			// Avoid evicting an active in-flight entry if possible.
			prev := el.Prev()
			found := false
			for prev != nil {
				pe := prev.Value.(*idempotencyEntry)
				if !pe.inFlight {
					delete(s.items, pe.key)
					s.order.Remove(prev)
					found = true
					break
				}
				prev = prev.Prev()
			}
			if !found {
				break
			}
			continue
		}
		delete(s.items, entry.key)
		s.order.Remove(el)
	}
}

// begin reserves a key for execution or returns a cached replay / conflict.
func (s *IdempotencyStore) begin(key string) (replay *idempotencyEntry, conflict bool, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	s.evictExpiredLocked(now)

	if el, exists := s.items[key]; exists {
		entry := el.Value.(*idempotencyEntry)
		if entry.inFlight {
			return nil, true, false
		}
		if !now.After(entry.expiresAt) {
			s.order.MoveToFront(el)
			copied := &idempotencyEntry{
				status:      entry.status,
				contentType: entry.contentType,
				body:        append([]byte(nil), entry.body...),
			}
			return copied, false, false
		}
		delete(s.items, key)
		s.order.Remove(el)
	}

	s.evictOldestLocked()
	entry := &idempotencyEntry{
		key:       key,
		inFlight:  true,
		expiresAt: now.Add(s.ttl),
	}
	el := s.order.PushFront(entry)
	s.items[key] = el
	return nil, false, true
}

func (s *IdempotencyStore) finish(key string, status int, contentType string, body []byte, cacheable bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	el, exists := s.items[key]
	if !exists {
		return
	}
	if !cacheable || status >= http.StatusInternalServerError || len(body) > s.maxBytes {
		delete(s.items, key)
		s.order.Remove(el)
		return
	}
	entry := el.Value.(*idempotencyEntry)
	entry.inFlight = false
	entry.status = status
	entry.contentType = contentType
	entry.body = append([]byte(nil), body...)
	entry.expiresAt = s.now().Add(s.ttl)
	s.order.MoveToFront(el)
}

func (s *IdempotencyStore) buildKey(r *http.Request, rawKey string) string {
	scope := ""
	if s.scopeFunc != nil {
		scope = strings.TrimSpace(s.scopeFunc(r))
	}
	if scope == "" {
		scope = ClientIP(r)
	}
	return r.Method + "\n" + r.URL.Path + "\n" + scope + "\n" + rawKey
}

// Middleware enforces Idempotency-Key deduplication on mutating HTTP requests.
func (s *IdempotencyStore) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}

		rawKey := strings.TrimSpace(r.Header.Get(IdempotencyKeyHeader))
		if rawKey == "" {
			next.ServeHTTP(w, r)
			return
		}
		if len(rawKey) > maxIdempotencyKeyLen {
			WriteError(w, BadRequest("INVALID_IDEMPOTENCY_KEY", "Idempotency-Key header exceeds maximum length"))
			return
		}

		cacheKey := s.buildKey(r, rawKey)
		replay, conflict, ok := s.begin(cacheKey)
		if conflict {
			WriteError(w, Conflict("IDEMPOTENCY_CONFLICT", "a request with this Idempotency-Key is already in progress"))
			return
		}
		if replay != nil {
			if replay.contentType != "" {
				w.Header().Set("Content-Type", replay.contentType)
			}
			w.Header().Set(IdempotentReplayHeader, "true")
			w.WriteHeader(replay.status)
			_, _ = w.Write(replay.body)
			return
		}
		if !ok {
			next.ServeHTTP(w, r)
			return
		}

		rec := &idempotencyRecorder{
			ResponseWriter: w,
			status:         http.StatusOK,
			maxBytes:       s.maxBytes,
		}
		completed := false
		defer func() {
			if !completed {
				s.finish(cacheKey, http.StatusInternalServerError, "", nil, false)
			}
		}()

		next.ServeHTTP(rec, r)
		completed = true

		s.finish(
			cacheKey,
			rec.status,
			rec.Header().Get("Content-Type"),
			rec.buf.Bytes(),
			!rec.overflow,
		)
	})
}

type idempotencyRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	buf         bytes.Buffer
	maxBytes    int
	overflow    bool
}

func (r *idempotencyRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status = code
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *idempotencyRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}
	if !r.overflow {
		if r.buf.Len()+len(p) > r.maxBytes {
			r.overflow = true
			r.buf.Reset()
		} else {
			_, _ = r.buf.Write(p)
		}
	}
	return r.ResponseWriter.Write(p)
}
