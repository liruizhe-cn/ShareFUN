package api_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
)

// SHAREFUN_TEST_IN_MEMORY=1 keeps the HTTP protocol and the ordinary test clients
// (cookies, TUS, streaming and SSE) but runs entirely on net.Pipe for hosts that
// cannot bind even a loopback socket. No dial in this mode leaves the process.
var (
	inMemoryHTTP  = os.Getenv("SHAREFUN_TEST_IN_MEMORY") == "1"
	testListeners sync.Map
	nextTestPort  atomic.Int32
)

func init() {
	if !inMemoryHTTP {
		return
	}
	http.DefaultTransport = &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		value, ok := testListeners.Load(addr)
		if !ok {
			return nil, fmt.Errorf("no in-memory test server at %q", addr)
		}
		l := value.(*pipeListener)
		client, server := net.Pipe()
		select {
		case l.incoming <- server:
			return client, nil
		case <-l.closed:
		case <-ctx.Done():
		}
		client.Close()
		server.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, net.ErrClosed
	}}
}

type pipeListener struct {
	addr     *net.TCPAddr
	incoming chan net.Conn
	closed   chan struct{}
	once     sync.Once
}

func (l *pipeListener) Addr() net.Addr { return l.addr }
func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.incoming:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func newAPITestServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	if !inMemoryHTTP {
		return httptest.NewServer(h)
	}
	l := &pipeListener{
		addr:     &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 20000 + int(nextTestPort.Add(1))},
		incoming: make(chan net.Conn),
		closed:   make(chan struct{}),
	}
	t.Cleanup(func() { testListeners.Delete(l.addr.String()) })
	testListeners.Store(l.addr.String(), l)
	ts := &httptest.Server{Listener: l, Config: &http.Server{Handler: h}}
	ts.Start()
	return ts
}
