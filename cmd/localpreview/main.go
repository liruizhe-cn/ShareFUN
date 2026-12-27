// Command localpreview runs the embedded application and real HTTP API on a
// temporary loopback listener. No production config or database is consulted.
package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"sharefun/internal/api"
	"sharefun/internal/config"
	"sharefun/internal/crypto"
	"sharefun/internal/db"
	"sharefun/internal/storage"
)

//go:embed study.png
var study []byte

func main() {
	open := flag.Bool("open", false, "open the one-time workspace URL in the default browser")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	err := run(ctx, *open)
	cancel()
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, open bool) error {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	host := ln.Addr().String()
	origin := "http://" + host
	dir, err := os.MkdirTemp("", "sharefun-local-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	setup, err := crypto.RandomBase64URL(24)
	if err != nil {
		return err
	}
	cfg := &config.Config{BootstrapToken: setup,
		DataDir: dir, Env: "development", PublicURL: origin, AllowInsecureHTTP: true,
		MaxFileSizeBytes: 512 << 20, MaxStorageBytes: 2 << 30, MinFreeDiskBytes: 256 << 20,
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
	app, err := api.NewServer(cfg, database, store, keys, logger, "2.0.0-local")
	if err != nil {
		return err
	}
	// Initialize before accepting any browser requests, including /setup.
	owner, err := seed(app, origin, setup)
	if err != nil {
		return err
	}
	token, err := crypto.RandomBase64URL(32)
	if err != nil {
		return err
	}
	entry := "/_preview/" + token
	expiry := time.Now().Add(10 * time.Minute)
	var spent atomic.Bool
	prefix := "local" + strconv.Itoa(ln.Addr().(*net.TCPAddr).Port) + "_"
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != host {
				http.Error(w, "Local preview only", http.StatusForbidden)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/_preview/") {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Referrer-Policy", "no-referrer")
				if r.URL.Path != entry || r.Method != "GET" || time.Now().After(expiry) || !spent.CompareAndSwap(false, true) {
					http.Error(w, "预览入口无效或已用过，请在已登录窗口打开首页，或重新启动本地预览。", http.StatusGone)
					return
				}
				owner.Name = prefix + owner.Name
				owner.MaxAge = 0
				http.SetCookie(w, owner)
				http.Redirect(w, r, "/welcome", http.StatusSeeOther)
				return
			}
			// Browsers share host cookies across ports. Keep this preview separate
			// from a normal ShareFUN instance also running on 127.0.0.1.
			cookies := r.Cookies()
			r.Header.Del("Cookie")
			for _, c := range cookies {
				if name, ok := strings.CutPrefix(c.Name, prefix); ok {
					c.Name = name
					r.AddCookie(c)
				}
			}
			app.ServeHTTP(&localWriter{ResponseWriter: w, prefix: prefix}, r)
		}),
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	fmt.Printf("ShareFUN 2.0 · 本机临时预览\n本机首页  %s/\n单文件上限 512 MiB，空间上限 2 GiB。链接仅在本机有效，按 Ctrl+C 停止并删除本次预览数据。\n", origin)
	url := origin + entry
	if !open || !openBrowser(url) {
		fmt.Printf("站长一次性入口（10 分钟内打开，请勿转发）\n%s\n", url)
	}
	select {
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := srv.Shutdown(drain); err != nil {
			_ = srv.Close()
		}
		return nil
	case err := <-done:
		return err
	}
}

func openBrowser(url string) bool {
	cmd := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmd = "/usr/bin/open"
	}
	return exec.Command(cmd, url).Run() == nil
}

type localWriter struct {
	http.ResponseWriter
	prefix string
	sent   bool
}

func (w *localWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *localWriter) WriteHeader(status int) {
	if w.sent {
		return
	}
	w.sent = true
	headers := w.Header().Values("Set-Cookie")
	for i, value := range headers {
		headers[i] = w.prefix + value
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *localWriter) Write(b []byte) (int, error) {
	if !w.sent {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}
func (w *localWriter) Flush() {
	if !w.sent {
		w.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Exercise the real setup, space creation and tus handlers in process. The
// examples use the same commit path as files selected in the browser.
func seed(app http.Handler, origin, setup string) (*http.Cookie, error) {
	var owner *http.Cookie
	var csrf string
	call := func(method, path string, data []byte, headers map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, origin+path, bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:1"
		if owner != nil {
			r.AddCookie(owner)
		}
		r.Header.Set("X-CSRF-Token", csrf)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, r)
		return rec
	}
	post := func(path string, fields map[string]string, out any) error {
		body, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		rec := call("POST", path, body, map[string]string{"Content-Type": "application/json"})
		if rec.Code != http.StatusCreated {
			return fmt.Errorf("preview %s: HTTP %d", path, rec.Code)
		}
		if owner == nil {
			for _, c := range rec.Result().Cookies() {
				if c.Name == "sf_admin_session" {
					owner = c
				}
			}
			if owner == nil {
				return errors.New("missing preview session")
			}
		}
		return json.Unmarshal(rec.Body.Bytes(), out)
	}
	pass, err := crypto.RandomBase64URL(24)
	if err != nil {
		return nil, err
	}
	var user struct {
		CSRF string `json:"csrf_token"`
	}
	if err := post("/api/v1/setup/init", map[string]string{"username": "Calvin", "password": pass, "setup_token": setup}, &user); err != nil {
		return nil, err
	}
	csrf = user.CSRF
	const journal = "镰仓 · 海岸线拍摄手记.txt"
	for _, item := range []struct {
		mode, title, name string
		data              []byte
	}{
		{"receive", "摄影组 · 固定收件箱", "", nil},
		{"send", journal, journal, []byte("镰仓 · 海岸线拍摄手记\n\n七里滨，傍晚。等电车开过去，让落日从最后一扇窗里露出来。\n\n交片时请保留原始比例和拍摄时间。\n")},
		{"relay", "钴蓝 · 视觉研究", "回流 01.png", study},
	} {
		var space api.SpaceDTO
		fields := map[string]string{"mode": item.mode, "title": item.title}
		if item.mode == "receive" {
			fields["receive_policy"] = "permanent"
		}
		if err := post("/api/v1/admin/spaces", fields, &space); err != nil {
			return nil, err
		}
		if item.data == nil {
			continue
		}
		filename, data := item.name, item.data
		n := strconv.Itoa(len(data))
		headers := map[string]string{"Tus-Resumable": "1.0.0", "X-ShareFun-Space-ID": space.ID, "Upload-Length": n, "Upload-Metadata": "filename " + base64.StdEncoding.EncodeToString([]byte(filename))}
		if item.mode == "relay" {
			var token string
			for _, link := range space.Links {
				if link.Role == "upload" {
					token = link.Token
				}
			}
			raw, _ := json.Marshal(map[string]string{"token": token})
			result := call("POST", "/api/v1/guest/unlock", raw, map[string]string{"Content-Type": "application/json"})
			var session struct {
				Token string `json:"session_token"`
			}
			if err := json.Unmarshal(result.Body.Bytes(), &session); err != nil || session.Token == "" {
				return nil, fmt.Errorf("preview relay: HTTP %d", result.Code)
			}
			headers["X-ShareFun-Guest-Session"] = session.Token
		}
		start := call("POST", "/api/v1/tus/", nil, headers)
		loc, err := url.Parse(start.Header().Get("Location"))
		if start.Code != http.StatusCreated || err != nil || !strings.HasPrefix(loc.Path, "/api/v1/tus/") {
			return nil, fmt.Errorf("preview upload: HTTP %d", start.Code)
		}
		delete(headers, "Upload-Length")
		delete(headers, "Upload-Metadata")
		headers["Content-Type"] = "application/offset+octet-stream"
		headers["Upload-Offset"] = "0"
		patch := call("PATCH", loc.RequestURI(), data, headers)
		if patch.Code != http.StatusNoContent || patch.Header().Get("Upload-Offset") != n {
			return nil, fmt.Errorf("preview upload commit: HTTP %d", patch.Code)
		}
	}
	return owner, nil
}
