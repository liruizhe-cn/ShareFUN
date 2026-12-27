// Command preview serves one disposable ShareFUN workspace over stdin/stdout.
// It does not bind a port, dial a network, read deployment configuration or
// participate in cmd/sharefun. Each line is a JSON request/response pair. Go's
// []byte JSON encoding supplies the base64 transport for binary request bodies.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"sharefun/internal/api"
	"sharefun/internal/config"
	"sharefun/internal/crypto"
	"sharefun/internal/db"
	"sharefun/internal/storage"
)

const origin = "sharefun://127.0.0.1"

type request struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers"`
	Body    []byte            `json:"body"`
}

type response struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    []byte            `json:"body"`
}

type bridge struct {
	handler http.Handler
	jar     *cookiejar.Jar
}

func empty(code int) response {
	return response{Status: code, Headers: map[string]string{}, Body: []byte{}}
}

func (b *bridge) serve(in request) response {
	if !strings.HasPrefix(in.Path, "/") || strings.HasPrefix(in.Path, "//") {
		return empty(http.StatusBadRequest)
	}
	// The jar uses ordinary loopback HTTP URLs. No HTTP client or transport is involved.
	req, err := http.NewRequest(in.Method, "http://127.0.0.1"+in.Path, bytes.NewReader(in.Body))
	if err != nil || req.URL.Host != "127.0.0.1" || req.URL.Fragment != "" {
		return empty(http.StatusBadRequest)
	}
	if path.Base(req.URL.Path) == "events" {
		return empty(http.StatusNoContent)
	}
	req.RequestURI = req.URL.RequestURI()
	req.RemoteAddr = "127.0.0.1:1"
	for k, v := range in.Headers {
		key := http.CanonicalHeaderKey(k)
		switch key {
		case "Cookie", "Host", "Content-Length", "Forwarded", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host":
			continue
		case "Origin":
			// WKWebView may serialize a custom scheme as an opaque origin.
			if v == "null" {
				v = origin
			}
		}
		req.Header.Set(key, v)
	}
	for _, c := range b.jar.Cookies(req.URL) {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	b.handler.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()
	b.jar.SetCookies(req.URL, res.Cookies())
	out := empty(res.StatusCode)
	for k, vals := range res.Header {
		if !strings.EqualFold(k, "Set-Cookie") {
			out.Headers[k] = strings.Join(vals, ", ")
		}
	}
	if loc := res.Header.Get("Location"); loc != "" && strings.HasPrefix(req.URL.Path, "/api/v1/tus") {
		u, err := url.Parse(loc)
		if err != nil || !strings.HasPrefix(u.Path, "/api/v1/tus/") {
			return empty(http.StatusInternalServerError)
		}
		out.Headers["Location"] = origin + u.RequestURI()
	}
	if req.Method != "HEAD" && rec.Body.Len() > 0 {
		out.Body = rec.Body.Bytes()
	}
	return out
}

func (b *bridge) seed(setup string) error {
	pass, err := crypto.RandomBase64URL(24)
	if err != nil {
		return err
	}
	var csrf string
	post := func(route string, data any, target any) error {
		body, err := json.Marshal(data)
		if err != nil {
			return err
		}
		res := b.serve(request{"POST", route, map[string]string{"Content-Type": "application/json", "X-CSRF-Token": csrf}, body})
		if res.Status != http.StatusCreated {
			return fmt.Errorf("preview setup %s returned HTTP %d", route, res.Status)
		}
		return json.Unmarshal(res.Body, target)
	}
	var owner struct {
		CSRF string `json:"csrf_token"`
	}
	if err := post("/api/v1/setup/init", map[string]string{"username": "Calvin", "password": pass, "setup_token": setup}, &owner); err != nil {
		return err
	}
	csrf = owner.CSRF
	const filename = "镰仓 · 海岸线拍摄手记.txt"
	for _, item := range []struct{ Mode, Title string }{
		{"relay", "《窗与框》终剪.mov"},
		{"send", filename},
		{"receive", "迎新晚会 · 摄影组"},
	} {
		var space api.SpaceDTO
		if err := post("/api/v1/admin/spaces", map[string]string{"mode": item.Mode, "title": item.Title}, &space); err != nil {
			return err
		}
		if item.Mode != "send" {
			continue
		}

		// Exercise the same two-step tus upload and commit path as the web app.
		data := []byte("镰仓 · 海岸线拍摄手记\n\n七里滨，傍晚。等电车开过去，让落日从最后一扇窗里露出来。\n\n交片时请保留原始比例和拍摄时间。\n")
		headers := map[string]string{
			"Tus-Resumable": "1.0.0", "X-CSRF-Token": csrf, "X-ShareFun-Space-ID": space.ID,
			"Upload-Length":   strconv.Itoa(len(data)),
			"Upload-Metadata": "filename " + base64.StdEncoding.EncodeToString([]byte(filename)),
		}
		start := b.serve(request{"POST", "/api/v1/tus/", headers, nil})
		if start.Status != http.StatusCreated {
			return fmt.Errorf("preview file creation returned HTTP %d", start.Status)
		}
		delete(headers, "Upload-Length")
		delete(headers, "Upload-Metadata")
		headers["Content-Type"] = "application/offset+octet-stream"
		headers["Upload-Offset"] = "0"
		patch := b.serve(request{"PATCH", strings.TrimPrefix(start.Headers["Location"], origin), headers, data})
		if patch.Status != http.StatusNoContent || patch.Headers["Upload-Offset"] != strconv.Itoa(len(data)) {
			return fmt.Errorf("preview file upload returned HTTP %d", patch.Status)
		}
	}
	return nil
}

func run(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "sharefun-preview-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	// Unlike the streaming server, this bridge holds a complete response in memory.
	setup, err := crypto.RandomBase64URL(24)
	if err != nil {
		return err
	}
	cfg := &config.Config{BootstrapToken: setup,
		DataDir: dir, Env: "development", PublicURL: origin, AllowInsecureHTTP: true,
		MaxFileSizeBytes: 64 << 20, MaxStorageBytes: 128 << 20, MinFreeDiskBytes: 64 << 20,
		MaxDiskUsageRatio: .98, StagingTTL: 72 * time.Hour, DefaultExpiry: 7 * 24 * time.Hour,
		BlobPurgeGrace: time.Minute, MaxConcurrentUploads: 4, MaxConcurrentDownload: 4,
		MaxConcurrentZips: 1, MaxConnPerIP: 16, RateLimitBurst: 120, TestFreeBytes: -1,
	}
	meta := filepath.Join(dir, "meta")
	database, err := db.Open(meta, filepath.Join(dir, "backups"))
	if err != nil {
		return err
	}
	defer database.Close()
	keys, err := crypto.CreateKeyBox(meta)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	slog.SetDefault(logger)
	store, err := storage.NewManager(cfg, database, logger)
	if err != nil {
		return err
	}
	if err := store.StartupReconcile(ctx); err != nil {
		return err
	}
	handler, err := api.NewServer(cfg, database, store, keys, logger, "2.0.0-preview")
	if err != nil {
		return err
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	b := bridge{handler, jar}
	if err := b.seed(setup); err != nil {
		return err
	}

	// A reader goroutine lets SIGTERM clean up the database even with idle stdin.
	lines := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		scan := bufio.NewScanner(os.Stdin)
		scan.Buffer(make([]byte, 64<<10), 96<<20)
		for scan.Scan() {
			lines <- bytes.Clone(scan.Bytes())
		}
		readErr <- scan.Err()
	}()
	enc := json.NewEncoder(os.Stdout)
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readErr:
			return err
		case line := <-lines:
			var in request
			out := empty(http.StatusBadRequest)
			if json.Unmarshal(line, &in) == nil {
				out = b.serve(in)
			}
			if err := enc.Encode(out); err != nil {
				return err
			}
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
