package ratelimit

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"sharefun/internal/config"
)

// ExtractClientIP parses X-Forwarded-For right-to-left, stripping only explicitly trusted proxies.
func ExtractClientIP(r *http.Request, cfg *config.Config) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peerIP := net.ParseIP(strings.TrimSpace(host))
	if peerIP == nil || !cfg.IsTrustedProxy(peerIP) {
		return strings.TrimSpace(host)
	}
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); xr != "" {
			return xr
		}
		return peerIP.String()
	}
	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(parts[i])
		ip := net.ParseIP(candidate)
		if ip == nil {
			continue
		}
		if !cfg.IsTrustedProxy(ip) {
			return ip.String()
		}
	}
	return peerIP.String()
}

// IsRequestHTTPS determines whether the incoming request arrived over TLS or trusted HTTPS proxy.
// Does NOT force Secure cookies on plain-HTTP Tailscale IP even when SHAREFUN_PUBLIC_URL=https://... is set (Audit #6).
func IsRequestHTTPS(r *http.Request, cfg *config.Config) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peerIP := net.ParseIP(strings.TrimSpace(host))
	if peerIP != nil && cfg.IsTrustedProxy(peerIP) {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			return true
		}
	}
	if cfg.IsPublicHTTPS() {
		if pu, err := url.Parse(cfg.PublicURL); err == nil && strings.EqualFold(pu.Host, r.Host) {
			return true
		}
	}
	return false
}

// IsLoopbackIP reports whether ipStr is a loopback address.
func IsLoopbackIP(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	return ip != nil && ip.IsLoopback()
}

type bucketEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// LimiterMap manages per-key token buckets with periodic cleanup.
type LimiterMap struct {
	mu      sync.Mutex
	entries map[string]*bucketEntry
	r       rate.Limit
	burst   int
}

func NewLimiterMap(rps float64, burst int) *LimiterMap {
	if burst < 1 {
		burst = 1
	}
	lm := &LimiterMap{
		entries: make(map[string]*bucketEntry),
		r:       rate.Limit(rps),
		burst:   burst,
	}
	go lm.cleanupLoop()
	return lm
}

func (l *LimiterMap) Allow(key string) bool {
	l.mu.Lock()
	e, ok := l.entries[key]
	if !ok {
		e = &bucketEntry{limiter: rate.NewLimiter(l.r, l.burst)}
		l.entries[key] = e
	}
	e.lastSeen = time.Now()
	l.mu.Unlock()
	return e.limiter.Allow()
}

func (l *LimiterMap) cleanupLoop() {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for range t.C {
		cutoff := time.Now().Add(-15 * time.Minute)
		l.mu.Lock()
		for k, v := range l.entries {
			if v.lastSeen.Before(cutoff) {
				delete(l.entries, k)
			}
		}
		l.mu.Unlock()
	}
}

// FailureTracker enforces progressive lockout / exponential backoff for login and passcodes.
type failureState struct {
	count       int
	lockedUntil time.Time
	lastSeen    time.Time
}

type FailureTracker struct {
	mu    sync.Mutex
	items map[string]*failureState
}

func NewFailureTracker() *FailureTracker {
	ft := &FailureTracker{items: make(map[string]*failureState)}
	go ft.cleanupLoop()
	return ft
}

func (f *FailureTracker) cleanupLoop() {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for range t.C {
		cutoff := time.Now().Add(-30 * time.Minute)
		f.mu.Lock()
		for k, st := range f.items {
			if st.lastSeen.Before(cutoff) && time.Now().After(st.lockedUntil) {
				delete(f.items, k)
			}
		}
		f.mu.Unlock()
	}
}

func (f *FailureTracker) Check(key string) (allowed bool, retryAfter time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.items[key]
	if !ok {
		return true, 0
	}
	now := time.Now()
	if now.Before(st.lockedUntil) {
		return false, time.Until(st.lockedUntil)
	}
	// Decay failure count after 30 minutes of quiet
	if now.Sub(st.lastSeen) > 30*time.Minute {
		delete(f.items, key)
	}
	return true, 0
}

func (f *FailureTracker) Count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if st, ok := f.items[key]; ok {
		return st.count
	}
	return 0
}

func (f *FailureTracker) RecordFailure(key string) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	st, ok := f.items[key]
	if !ok {
		st = &failureState{}
		f.items[key] = st
	}
	st.count++
	st.lastSeen = now
	var lock time.Duration
	switch {
	case st.count >= 8:
		lock = 15 * time.Minute
	case st.count == 7:
		lock = 2 * time.Minute
	case st.count == 6:
		lock = 60 * time.Second
	case st.count == 5:
		lock = 15 * time.Second
	case st.count == 4:
		lock = 5 * time.Second
	case st.count == 3:
		lock = 2 * time.Second
	}
	if lock > 0 {
		st.lockedUntil = now.Add(lock)
	}
	return lock
}

func (f *FailureTracker) Reset(key string) {
	f.mu.Lock()
	delete(f.items, key)
	f.mu.Unlock()
}

// BandwidthManager provides hot-reloadable global + per-transfer token-bucket throttling with CIDR bypass.
type BandwidthManager struct {
	mu            sync.RWMutex
	uploadLim     *rate.Limiter
	downloadLim   *rate.Limiter
	perTransferBS int64
	cfg           *config.Config
}

func NewBandwidthManager(cfg *config.Config) *BandwidthManager {
	bm := &BandwidthManager{cfg: cfg}
	bm.Update(cfg.GlobalUploadBPS, cfg.GlobalDownloadBPS, cfg.PerTransferBPS)
	return bm
}

func (b *BandwidthManager) Update(globalUpBPS, globalDownBPS, perTransferBPS int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.uploadLim = makeLimiter(globalUpBPS)
	b.downloadLim = makeLimiter(globalDownBPS)
	b.perTransferBS = perTransferBPS
}

func makeLimiter(bps int64) *rate.Limiter {
	if bps <= 0 {
		return nil
	}
	burst := int(bps / 4)
	if burst < 64*1024 {
		burst = 64 * 1024
	}
	if burst > 4*1024*1024 {
		burst = 4 * 1024 * 1024
	}
	return rate.NewLimiter(rate.Limit(bps), burst)
}

func (b *BandwidthManager) WrapReader(ctx context.Context, r io.Reader, clientIP string, isUpload bool) io.Reader {
	ip := net.ParseIP(clientIP)
	if b.cfg.IsThrottleBypassed(ip) {
		return r
	}
	b.mu.RLock()
	var g *rate.Limiter
	if isUpload {
		g = b.uploadLim
	} else {
		g = b.downloadLim
	}
	per := makeLimiter(b.perTransferBS)
	b.mu.RUnlock()
	if g == nil && per == nil {
		return r
	}
	return &throttledReader{ctx: ctx, r: r, global: g, local: per}
}

type throttledReader struct {
	ctx    context.Context
	r      io.Reader
	global *rate.Limiter
	local  *rate.Limiter
}

func (t *throttledReader) Read(p []byte) (int, error) {
	if len(p) > 256*1024 {
		p = p[:256*1024]
	}
	n, err := t.r.Read(p)
	if n > 0 {
		if t.global != nil {
			if werr := t.global.WaitN(t.ctx, n); werr != nil {
				return n, werr
			}
		}
		if t.local != nil {
			if werr := t.local.WaitN(t.ctx, n); werr != nil {
				return n, werr
			}
		}
	}
	return n, err
}

// Semaphore bounds concurrency with non-blocking TryAcquire and safe runtime Resize.
type Semaphore struct {
	mu    sync.Mutex
	inUse int
	limit int
}

func NewSemaphore(limit int) *Semaphore {
	if limit < 1 {
		limit = 1
	}
	return &Semaphore{limit: limit}
}

func (s *Semaphore) TryAcquire() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inUse >= s.limit {
		return false
	}
	s.inUse++
	return true
}

func (s *Semaphore) Release() {
	s.mu.Lock()
	if s.inUse > 0 {
		s.inUse--
	}
	s.mu.Unlock()
}

func (s *Semaphore) Resize(newLimit int) {
	if newLimit < 1 {
		newLimit = 1
	}
	s.mu.Lock()
	s.limit = newLimit
	s.mu.Unlock()
}

func (s *Semaphore) Stats() (inUse, limit int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inUse, s.limit
}
