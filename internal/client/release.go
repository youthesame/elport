package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const DefaultReleaseURL = "https://github.com/youthesame/elport"

var trustedAssetOrigins = []string{
	"https://github.com:443",
	"https://objects.githubusercontent.com:443",
	"https://release-assets.githubusercontent.com:443",
}

type ReleaseClient struct {
	base     string
	basePath string
	origin   string
	trusted  []string
	idle     time.Duration
	noFollow *http.Client
	follow   *http.Client
}

func NewReleaseClient(baseURL string, opts ...Option) (*ReleaseClient, error) {
	parsed, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil {
		return nil, err
	}
	origin, ok := canonicalHTTPSOrigin(parsed)
	if !ok || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return nil, fmt.Errorf("release URL must be a plain https:// URL: %s", baseURL)
	}
	cfg := options{dialTimeout: DefaultDialTimeout, idleTimeout: DefaultIdleTimeout}
	for _, opt := range opts {
		opt(&cfg)
	}
	transport, err := cfg.transports.get(origin, cfg, true)
	if err != nil {
		return nil, err
	}
	r := &ReleaseClient{
		base:     parsed.String(),
		basePath: parsed.Path,
		origin:   origin,
		trusted:  trustedAssetOrigins,
		idle:     cfg.idleTimeout,
	}
	r.noFollow = &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	r.follow = &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirectHops {
				return errors.New("stopped after 10 redirects")
			}
			next, ok := canonicalHTTPSOrigin(req.URL)
			if !ok || (next != r.origin && !slices.Contains(r.trusted, next)) {
				return fmt.Errorf("refusing redirect to untrusted origin: %s", redactURL(req.URL))
			}
			return nil
		},
	}
	return r, nil
}

func redactURL(u *url.URL) string {
	c := *u
	c.User = nil
	c.RawQuery = ""
	c.ForceQuery = false
	c.Fragment = ""
	c.RawFragment = ""
	return c.String()
}

func releaseConnError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		safe := "(unparseable URL)"
		if p, perr := url.Parse(ue.URL); perr == nil {
			safe = redactURL(p)
		}
		err = &url.Error{Op: ue.Op, URL: safe, Err: ue.Err}
	}
	return fmt.Errorf("could not reach GitHub Releases: %w", err)
}

func (r *ReleaseClient) LatestTag(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := r.noFollow.Do(req)
	if err != nil {
		return "", releaseConnError(err)
	}
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return "", fmt.Errorf("latest release lookup returned HTTP %d (expected a redirect)", resp.StatusCode)
	}
	loc, err := resp.Location()
	if err != nil {
		return "", fmt.Errorf("latest release redirect has no valid Location: %w", err)
	}
	origin, ok := canonicalHTTPSOrigin(loc)
	tag, found := strings.CutPrefix(loc.Path, r.basePath+"/releases/tag/")
	if !ok || origin != r.origin || !found || tag == "" || strings.Contains(tag, "/") {
		return "", fmt.Errorf("unexpected latest release redirect: %s", redactURL(loc))
	}
	return tag, nil
}

func (r *ReleaseClient) Download(ctx context.Context, tag, assetName string, maxBytes int64) ([]byte, error) {
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	target := r.base + "/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(assetName)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.follow.Do(req)
	if err != nil {
		return nil, releaseConnError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: HTTP %d", redactURL(resp.Request.URL), resp.StatusCode)
	}
	data, err := readAllWithIdleTimeout(reqCtx, io.LimitReader(resp.Body, maxBytes+1), r.idle, cancel, 0)
	if err != nil {
		return nil, releaseConnError(err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download %s: larger than %d bytes", redactURL(req.URL), maxBytes)
	}
	return data, nil
}
