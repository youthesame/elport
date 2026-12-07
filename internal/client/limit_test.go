package client_test

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/youthesame/elport/internal/client"
	"github.com/youthesame/elport/internal/config"
)

type endlessReader struct {
	served atomic.Int64
}

func newLimitServer(t *testing.T, status int, body string, endless *endlessReader) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		if endless == nil {
			_, _ = w.Write([]byte(body))
			return
		}
		flusher := w.(http.Flusher)
		chunk := []byte(strings.Repeat("x", 1024))
		for range 4096 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
			endless.served.Add(int64(len(chunk)))
			flusher.Flush()
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func limitClient(t *testing.T, srv *httptest.Server, opts ...client.Option) *client.Client {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	c, err := client.New(srv.URL, config.NewAPIKey("1-k"), true, append([]client.Option{client.WithRootCAs(pool)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestMaxResponseBytesAllowsBodyAtLimit(t *testing.T) {
	srv := newLimitServer(t, http.StatusOK, "0123456789", nil)
	data, err := limitClient(t, srv, client.WithMaxResponseBytes(10)).Download(context.Background(), "experiments", 1, 2)
	if err != nil || string(data) != "0123456789" {
		t.Fatalf("download at limit: %q, %v", data, err)
	}
}

func TestMaxResponseBytesRejectsOversizedBody(t *testing.T) {
	srv := newLimitServer(t, http.StatusOK, "0123456789A", nil)
	_, err := limitClient(t, srv, client.WithMaxResponseBytes(10)).Download(context.Background(), "experiments", 1, 2)
	var tooLarge client.ResponseTooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Limit != 10 || !strings.Contains(err.Error(), "10-byte") {
		t.Fatalf("expected size-limit error, got %v", err)
	}
}

func TestMaxResponseBytesStopsChunkedStreamEarly(t *testing.T) {
	endless := &endlessReader{}
	srv := newLimitServer(t, http.StatusOK, "", endless)
	_, err := limitClient(t, srv, client.WithMaxResponseBytes(8*1024)).Download(context.Background(), "experiments", 1, 2)
	var tooLarge client.ResponseTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("expected size-limit error, got %v", err)
	}
	if served := endless.served.Load(); served >= 4096*1024 {
		t.Fatalf("client drained the whole stream (%d bytes) instead of stopping at the limit", served)
	}
}

func TestMaxResponseBytesCoversErrorResponses(t *testing.T) {
	srv := newLimitServer(t, http.StatusInternalServerError, strings.Repeat("e", 64), nil)
	_, err := limitClient(t, srv, client.WithMaxResponseBytes(16)).Get(context.Background(), "experiments", 1)
	var tooLarge client.ResponseTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("expected size-limit error on non-2xx, got %v", err)
	}
}

func TestDefaultResponseSizeIsUnbounded(t *testing.T) {
	body := strings.Repeat("z", 64*1024)
	srv := newLimitServer(t, http.StatusOK, body, nil)
	data, err := limitClient(t, srv).Download(context.Background(), "experiments", 1, 2)
	if err != nil || len(data) != len(body) {
		t.Fatalf("unbounded download: %d bytes, %v", len(data), err)
	}
}
