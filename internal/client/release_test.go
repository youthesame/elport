package client

import (
	"bytes"
	"context"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func newTestReleaseClient(t *testing.T, srv *httptest.Server, path string) *ReleaseClient {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	r, err := NewReleaseClient(srv.URL+path, WithRootCAs(pool))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNewReleaseClientRequiresHTTPS(t *testing.T) {
	for _, raw := range []string{"http://github.com/youthesame/elport", "https://github.com/x?y=1", "not a url"} {
		if _, err := NewReleaseClient(raw); err == nil {
			t.Errorf("NewReleaseClient(%q) succeeded", raw)
		}
	}
	if _, err := NewReleaseClient(DefaultReleaseURL); err != nil {
		t.Fatal(err)
	}
}

func TestLatestTag(t *testing.T) {
	var gotAuth string
	var location string
	status := http.StatusFound
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/o/elport/releases/latest" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	rc := newTestReleaseClient(t, srv, "/o/elport")
	ctx := context.Background()

	location = "/o/elport/releases/tag/v0.3.0"
	tag, err := rc.LatestTag(ctx)
	if err != nil || tag != "v0.3.0" {
		t.Fatalf("LatestTag = %q, %v", tag, err)
	}
	if gotAuth != "" {
		t.Fatalf("release request sent Authorization %q", gotAuth)
	}

	location = srv.URL + "/o/elport/releases/tag/v0.4.0"
	status = http.StatusMovedPermanently
	if tag, err := rc.LatestTag(ctx); err != nil || tag != "v0.4.0" {
		t.Fatalf("absolute redirect: %q, %v", tag, err)
	}

	status = http.StatusFound
	for _, bad := range []string{
		"/o/elport/releases",
		"/o/other/releases/tag/v0.3.0",
		"/o/elport/releases/tag/",
		"/o/elport/releases/tag/v0.3.0/extra",
		"https://evil.example/o/elport/releases/tag/v0.3.0",
		strings.Replace(srv.URL, "https://", "http://", 1) + "/o/elport/releases/tag/v0.3.0",
	} {
		location = bad
		if tag, err := rc.LatestTag(ctx); err == nil {
			t.Errorf("Location %q accepted as %q", bad, tag)
		}
	}

	location = ""
	status = http.StatusOK
	if _, err := rc.LatestTag(ctx); err == nil || !strings.Contains(err.Error(), "HTTP 200") {
		t.Fatalf("non-redirect error = %v", err)
	}
}

func TestReleaseDownload(t *testing.T) {
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("other"))
	}))
	defer other.Close()
	var gotAuth []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/o/elport/releases/download/v0.3.0/checksums.txt":
			_, _ = w.Write([]byte("sums"))
		case "/o/elport/releases/download/v0.3.0/redirected":
			http.Redirect(w, r, "/asset-store/blob?token=SECRET", http.StatusFound)
		case "/asset-store/blob":
			_, _ = w.Write([]byte("blob"))
		case "/o/elport/releases/download/v0.3.0/cross":
			http.Redirect(w, r, other.URL+"/blob?token=SECRET", http.StatusFound)
		case "/o/elport/releases/download/v0.3.0/plain":
			http.Redirect(w, r, "http://"+r.Host+"/blob", http.StatusFound)
		case "/o/elport/releases/download/v0.3.0/missing":
			http.Redirect(w, r, "/asset-store/gone?token=SECRET", http.StatusFound)
		case "/o/elport/releases/download/v0.3.0/big":
			_, _ = w.Write(bytes.Repeat([]byte("x"), 100))
		case "/o/elport/releases/download/v0.3.0/loop":
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rc := newTestReleaseClient(t, srv, "/o/elport")
	ctx := context.Background()

	data, err := rc.Download(ctx, "v0.3.0", "checksums.txt", 1024)
	if err != nil || string(data) != "sums" {
		t.Fatalf("Download = %q, %v", data, err)
	}
	if data, err := rc.Download(ctx, "v0.3.0", "redirected", 1024); err != nil || string(data) != "blob" {
		t.Fatalf("same-origin redirect = %q, %v", data, err)
	}
	for _, a := range gotAuth {
		if a != "" {
			t.Fatalf("release request sent Authorization %q", a)
		}
	}

	if _, err := rc.Download(ctx, "v9.9.9", "nope", 1024); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("404 error = %v", err)
	}
	_, err = rc.Download(ctx, "v0.3.0", "missing", 1024)
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("redirected 404 error must be redacted: %v", err)
	}
	_, err = rc.Download(ctx, "v0.3.0", "cross", 1024)
	if err == nil || !strings.Contains(err.Error(), "untrusted origin") || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("cross-host redirect error = %v", err)
	}
	if _, err := rc.Download(ctx, "v0.3.0", "plain", 1024); err == nil {
		t.Fatal("http redirect accepted")
	}
	if _, err := rc.Download(ctx, "v0.3.0", "loop", 1024); err == nil || !strings.Contains(err.Error(), "10 redirects") {
		t.Fatalf("redirect loop error = %v", err)
	}
	if _, err := rc.Download(ctx, "v0.3.0", "big", 99); err == nil || !strings.Contains(err.Error(), "larger than 99 bytes") {
		t.Fatalf("cap error = %v", err)
	}
	if data, err := rc.Download(ctx, "v0.3.0", "big", 100); err != nil || len(data) != 100 {
		t.Fatalf("exact cap = %d, %v", len(data), err)
	}

	otherURL, _ := url.Parse(other.URL)
	o, _ := canonicalHTTPSOrigin(otherURL)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	pool.AddCert(other.Certificate())
	rc2, err := NewReleaseClient(srv.URL+"/o/elport", WithRootCAs(pool))
	if err != nil {
		t.Fatal(err)
	}
	rc2.trusted = []string{o}
	if data, err := rc2.Download(ctx, "v0.3.0", "cross", 1024); err != nil || string(data) != "other" {
		t.Fatalf("allowlisted asset origin = %q, %v", data, err)
	}
}
