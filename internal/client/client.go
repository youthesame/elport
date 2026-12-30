package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/idna"

	"github.com/youthesame/elport/internal/config"
	"github.com/youthesame/elport/internal/frontmatter"
	"github.com/youthesame/elport/internal/plan"
)

const (
	DefaultDialTimeout = 10 * time.Second
	DefaultIdleTimeout = 120 * time.Second
	maxRedirectHops    = 10
)

type NotFoundError struct {
	Msg string
}

func (e NotFoundError) Error() string {
	return e.Msg
}

type ConnectionError struct {
	Root string
	Err  error
}

func (e ConnectionError) Error() string {
	return fmt.Sprintf("could not reach %s (connection failed): %v", e.Root, e.Err)
}

func (e ConnectionError) Unwrap() error {
	return e.Err
}

type ResponseTooLargeError struct {
	Limit int64
}

func (e ResponseTooLargeError) Error() string {
	return fmt.Sprintf("response exceeds the %d-byte size limit", e.Limit)
}

type Option func(*options)

type options struct {
	dialTimeout time.Duration
	idleTimeout time.Duration
	rootCAs     *x509.CertPool
	readOnly    bool
	maxBytes    int64
	transports  *TransportCache
}

type TransportCache struct {
	mu        sync.Mutex
	key       transportKey
	transport *http.Transport
}

type transportKey struct {
	origin      string
	verifySSL   bool
	dialTimeout time.Duration
	idleTimeout time.Duration
	rootCAs     *x509.CertPool
	caFile      string
	caSum       [sha256.Size]byte
}

func NewTransportCache() *TransportCache {
	return &TransportCache{}
}

func WithTransportCache(cache *TransportCache) Option {
	return func(o *options) {
		o.transports = cache
	}
}

func (tc *TransportCache) get(origin string, cfg options, verifySSL bool) (*http.Transport, error) {
	if tc == nil {
		caFile, caPEM, err := caBundle(cfg, verifySSL)
		if err != nil {
			return nil, err
		}
		return newTransport(cfg, verifySSL, caFile, caPEM)
	}
	var old *http.Transport
	defer func() {
		if old != nil {
			old.CloseIdleConnections()
		}
	}()
	tc.mu.Lock()
	defer tc.mu.Unlock()
	caFile, caPEM, err := caBundle(cfg, verifySSL)
	if err != nil {
		old, tc.transport, tc.key = tc.transport, nil, transportKey{}
		return nil, err
	}
	key := transportKey{
		origin:      origin,
		verifySSL:   verifySSL,
		dialTimeout: cfg.dialTimeout,
		idleTimeout: cfg.idleTimeout,
		rootCAs:     cfg.rootCAs,
		caFile:      caFile,
		caSum:       sha256.Sum256(caPEM),
	}
	if tc.transport != nil && tc.key == key {
		return tc.transport, nil
	}
	old, tc.transport, tc.key = tc.transport, nil, transportKey{}
	t, err := newTransport(cfg, verifySSL, caFile, caPEM)
	if err != nil {
		return nil, err
	}
	tc.key = key
	tc.transport = t
	return t, nil
}

func WithMaxResponseBytes(limit int64) Option {
	return func(o *options) {
		o.maxBytes = limit
	}
}

func WithTimeouts(dial, idle time.Duration) Option {
	return func(o *options) {
		if dial > 0 {
			o.dialTimeout = dial
		}
		if idle > 0 {
			o.idleTimeout = idle
		}
	}
}

func WithReadOnly(readOnly bool) Option {
	return func(o *options) {
		o.readOnly = readOnly
	}
}

func WithRootCAs(pool *x509.CertPool) Option {
	return func(o *options) {
		o.rootCAs = pool
	}
}

type Client struct {
	resolve     func() (*Client, error)
	root        string
	base        string
	origin      string
	key         config.APIKey
	idleTimeout time.Duration
	httpClient  *http.Client
	readOnly    bool
	maxBytes    int64

	mu       sync.Mutex
	identity map[string]any
	infoSet  bool
	infoVal  map[string]any
	infoErr  error
	catalogs map[string][]map[string]any
}

func NewLazy(resolve func() (*Client, error)) *Client {
	return &Client{resolve: sync.OnceValues(resolve)}
}

func (c *Client) unwrap() (*Client, error) {
	if c.resolve == nil {
		return c, nil
	}
	resolved, err := c.resolve()
	if err != nil {
		return nil, err
	}
	if resolved == nil {
		return nil, errors.New("lazy client resolver returned nil")
	}
	return resolved.unwrap()
}

type idleTimeoutConn struct {
	net.Conn
	idle time.Duration
}

func (c *idleTimeoutConn) Read(p []byte) (int, error) {
	if c.idle > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.idle))
	}
	return c.Conn.Read(p)
}

func (c *idleTimeoutConn) Write(p []byte) (int, error) {
	if c.idle > 0 {
		_ = c.Conn.SetWriteDeadline(time.Now().Add(c.idle))
	}
	return c.Conn.Write(p)
}

func canonicalHTTPSOrigin(u *url.URL) (string, bool) {
	if u == nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return "", false
	}
	rawHost := u.Hostname()
	if rawHost == "" {
		return "", false
	}
	var host string
	if addr, err := netip.ParseAddr(rawHost); err == nil {
		host = addr.String()
	} else {
		ascii, err := idna.Lookup.ToASCII(rawHost)
		if err != nil || ascii == "" {
			return "", false
		}
		host = strings.ToLower(ascii)
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return "https://" + net.JoinHostPort(host, port), true
}

func caBundle(cfg options, verifySSL bool) (string, []byte, error) {
	if cfg.rootCAs != nil || !verifySSL {
		return "", nil, nil
	}
	certFile := os.Getenv("SSL_CERT_FILE")
	if certFile == "" {
		certFile = os.Getenv("REQUESTS_CA_BUNDLE")
	}
	if certFile == "" {
		return "", nil, nil
	}
	pemBytes, err := os.ReadFile(certFile)
	if err != nil {
		return "", nil, fmt.Errorf("read CA bundle: %w", err)
	}
	return certFile, pemBytes, nil
}

func newTransport(cfg options, verifySSL bool, caFile string, caPEM []byte) (*http.Transport, error) {
	dialer := &net.Dialer{
		Timeout:   cfg.dialTimeout,
		KeepAlive: 30 * time.Second,
	}
	rootCAs := cfg.rootCAs
	if caFile != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("invalid certificate in CA bundle: %s", caFile)
		}
		rootCAs = pool
	}
	tlsCfg := &tls.Config{
		InsecureSkipVerify: !verifySSL,
		RootCAs:            rootCAs,
	}
	idle := cfg.idleTimeout
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &idleTimeoutConn{Conn: conn, idle: idle}, nil
		},
		TLSClientConfig:       tlsCfg,
		TLSHandshakeTimeout:   cfg.dialTimeout,
		ResponseHeaderTimeout: cfg.idleTimeout,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
	}
	return transport, nil
}

func New(baseURL string, apiKey config.APIKey, verifySSL bool, opts ...Option) (*Client, error) {
	if err := config.RequireHTTPS(baseURL); err != nil {
		return nil, err
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	origin, ok := canonicalHTTPSOrigin(parsed)
	if !ok {
		return nil, fmt.Errorf("base_url must start with https://: %s", baseURL)
	}

	cfg := options{
		dialTimeout: DefaultDialTimeout,
		idleTimeout: DefaultIdleTimeout,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	transport, err := cfg.transports.get(origin, cfg, verifySSL)
	if err != nil {
		return nil, err
	}

	hc := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirectHops {
				return errors.New("stopped after 10 redirects")
			}
			nextOrigin, ok := canonicalHTTPSOrigin(req.URL)
			if !ok || nextOrigin != origin {
				return fmt.Errorf("refusing redirect across origin or scheme: %s", req.URL.Redacted())
			}
			req.Header.Set("Authorization", apiKey.Reveal())
			return nil
		},
	}

	root := strings.TrimRight(baseURL, "/")
	return &Client{
		root:        root,
		base:        root + "/api/v2",
		origin:      origin,
		key:         apiKey,
		idleTimeout: cfg.idleTimeout,
		httpClient:  hc,
		readOnly:    cfg.readOnly,
		maxBytes:    cfg.maxBytes,
		catalogs:    map[string][]map[string]any{},
	}, nil
}

func (c *Client) Root() string {
	c, err := c.unwrap()
	if err != nil {
		return ""
	}
	return c.root
}

func (c *Client) ReadOnly() bool {
	c, err := c.unwrap()
	if err != nil {
		return false
	}
	return c.readOnly
}

func (c *Client) KeyIDPrefix() string {
	c, err := c.unwrap()
	if err != nil {
		return ""
	}
	raw := c.key.Reveal()
	dash := strings.IndexByte(raw, '-')
	if dash <= 0 {
		return ""
	}
	prefix := raw[:dash]
	for i := range len(prefix) {
		if prefix[i] < '0' || prefix[i] > '9' {
			return ""
		}
	}
	return prefix
}

func entityPath(entity string, eid int, suffix string) (string, error) {
	id, err := frontmatter.ValidateID(eid)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("/%s/%d%s", entity, id, suffix), nil
}

func normalizeEntity(entity map[string]any) map[string]any {
	if entity == nil {
		return map[string]any{}
	}
	if v, exists := entity["body"]; exists && v == nil {
		entity["body"] = ""
	}
	return entity
}

func readAllWithIdleTimeout(ctx context.Context, r io.Reader, idle time.Duration, cancel context.CancelFunc, limit int64) ([]byte, error) {
	if limit > 0 {
		r = io.LimitReader(r, limit+1)
	}
	var timedOut atomic.Bool
	timer := time.AfterFunc(idle, func() {
		timedOut.Store(true)
		cancel()
	})
	defer timer.Stop()

	var out bytes.Buffer
	buf := make([]byte, 32*1024)
	for {
		timer.Reset(idle)
		n, err := r.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
			if limit > 0 && int64(out.Len()) > limit {
				return nil, ResponseTooLargeError{Limit: limit}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if timedOut.Load() {
					return nil, context.DeadlineExceeded
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return out.Bytes(), nil
			}
			return nil, err
		}
	}
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, contentType string, body io.Reader, getBody func() (io.ReadCloser, error)) (int, http.Header, []byte, error) {
	c, err := c.unwrap()
	if err != nil {
		return 0, nil, nil, err
	}
	if c.readOnly && method != http.MethodGet {
		return 0, nil, nil, fmt.Errorf("refusing %s %s: read-only mode is enabled", method, strings.TrimLeft(path, "/"))
	}
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	fullURL := c.base + path
	if len(query) > 0 {
		sep := "?"
		if strings.Contains(fullURL, "?") {
			sep = "&"
		}
		fullURL += sep + query.Encode()
	}

	req, err := http.NewRequestWithContext(reqCtx, method, fullURL, body)
	if err != nil {
		return 0, nil, nil, err
	}
	if getBody != nil {
		req.GetBody = getBody
	}
	req.Header.Set("Authorization", c.key.Reveal())
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, ConnectionError{Root: c.root, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := readAllWithIdleTimeout(reqCtx, resp.Body, c.idleTimeout, cancel, c.maxBytes)
	if errors.As(err, new(ResponseTooLargeError)) {
		return 0, nil, nil, err
	}
	if err != nil {
		return 0, nil, nil, ConnectionError{Root: c.root, Err: err}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := string(data)
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		denied := ""
		if resp.StatusCode == http.StatusForbidden {
			denied = fmt.Sprintf("this API key may not %s %s: ", method, strings.TrimLeft(path, "/"))
		}
		msg := fmt.Sprintf("API %d: %s%s", resp.StatusCode, denied, snippet)
		if resp.StatusCode == http.StatusNotFound {
			return resp.StatusCode, resp.Header, nil, NotFoundError{Msg: msg}
		}
		return resp.StatusCode, resp.Header, nil, errors.New(msg)
	}
	return resp.StatusCode, resp.Header, data, nil
}

func decodeJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(dst)
}

func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, payload any) (http.Header, []byte, error) {
	var body io.Reader
	ct := ""
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, err
		}
		body = bytes.NewReader(raw)
		ct = "application/json"
	}
	_, hdr, data, err := c.do(ctx, method, path, query, ct, body, nil)
	return hdr, data, err
}

func (c *Client) Me(ctx context.Context) (map[string]any, error) {
	c, err := c.unwrap()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.identity != nil {
		return c.identity, nil
	}
	_, data, err := c.doJSON(ctx, http.MethodGet, "/users/me", nil, nil)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	if err := decodeJSON(data, &res); err != nil {
		return nil, err
	}
	c.identity = res
	return res, nil
}

func (c *Client) Info(ctx context.Context) (map[string]any, error) {
	c, err := c.unwrap()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.infoErr != nil {
		return nil, c.infoErr
	}
	if c.infoSet {
		return c.infoVal, nil
	}
	_, data, err := c.doJSON(ctx, http.MethodGet, "/info", nil, nil)
	if err == nil {
		err = decodeJSON(data, &c.infoVal)
	}
	if err != nil {
		c.infoVal = nil
		c.infoErr = err
		return nil, err
	}
	c.infoSet = true
	return c.infoVal, nil
}

func (c *Client) APIKeys(ctx context.Context) ([]map[string]any, error) {
	_, data, err := c.doJSON(ctx, http.MethodGet, "/apikeys", nil, nil)
	if err != nil {
		return nil, err
	}
	var res []map[string]any
	if err := decodeJSON(data, &res); err != nil {
		return nil, err
	}
	return res, nil
}

func getEntityJSON[T any](ctx context.Context, c *Client, entity string, eid int, suffix string) (T, error) {
	var res T
	p, err := entityPath(entity, eid, suffix)
	if err != nil {
		return res, err
	}
	_, data, err := c.doJSON(ctx, http.MethodGet, p, nil, nil)
	if err != nil {
		return res, err
	}
	err = decodeJSON(data, &res)
	return res, err
}

func (c *Client) GetRaw(ctx context.Context, entity string, eid int) (map[string]any, error) {
	return getEntityJSON[map[string]any](ctx, c, entity, eid, "")
}

func (c *Client) Get(ctx context.Context, entity string, eid int) (map[string]any, error) {
	res, err := c.GetRaw(ctx, entity, eid)
	if err != nil {
		return nil, err
	}
	return normalizeEntity(res), nil
}

func (c *Client) Revisions(ctx context.Context, entity string, eid int) ([]map[string]any, error) {
	return getEntityJSON[[]map[string]any](ctx, c, entity, eid, "/revisions")
}

func (c *Client) Revision(ctx context.Context, entity string, eid, revID int) (map[string]any, error) {
	validRev, err := frontmatter.ValidateID(revID)
	if err != nil {
		return nil, err
	}
	return getEntityJSON[map[string]any](ctx, c, entity, eid, fmt.Sprintf("/revisions/%d", validRev))
}

func idFromLocation(hdr http.Header) string {
	loc := strings.TrimRight(hdr.Get("Location"), "/")
	if loc == "" {
		return ""
	}
	if idx := strings.LastIndexByte(loc, '/'); idx >= 0 {
		return loc[idx+1:]
	}
	return loc
}

func (c *Client) Create(ctx context.Context, entity, title string, contentType int) (map[string]any, error) {
	if contentType != 1 && contentType != 2 {
		contentType = 1
	}
	payload := map[string]any{
		"title":        title,
		"body":         "",
		"content_type": contentType,
	}
	hdr, data, err := c.doJSON(ctx, http.MethodPost, "/"+entity, nil, payload)
	if err != nil {
		return nil, err
	}
	res := map[string]any{}
	if len(bytes.TrimSpace(data)) > 0 {
		_ = decodeJSON(data, &res)
		if res == nil {
			res = map[string]any{}
		}
	}
	if _, hasID := res["id"]; !hasID {
		if locID := idFromLocation(hdr); locID != "" {
			res["id"] = locID
		}
	}
	return res, nil
}

func (c *Client) Patch(ctx context.Context, entity string, eid int, payload map[string]any) (map[string]any, error) {
	p, err := entityPath(entity, eid, "")
	if err != nil {
		return nil, err
	}
	_, data, err := c.doJSON(ctx, http.MethodPatch, p, nil, payload)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	if err := decodeJSON(data, &res); err != nil {
		return map[string]any{}, nil
	}
	return normalizeEntity(res), nil
}

func (c *Client) Uploads(ctx context.Context, entity string, eid int) ([]map[string]any, error) {
	return getEntityJSON[[]map[string]any](ctx, c, entity, eid, "/uploads")
}

func (c *Client) Comments(ctx context.Context, entity string, eid int) ([]map[string]any, error) {
	return getEntityJSON[[]map[string]any](ctx, c, entity, eid, "/comments")
}

func openMultipartBody(approved plan.ApprovedUploadPath, boundary string) (io.ReadCloser, error) {
	f, err := approved.Open()
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	if err := mw.SetBoundary(boundary); err != nil {
		_ = f.Close()
		_ = pw.Close()
		_ = pr.Close()
		return nil, err
	}
	fileName := filepath.Base(approved.Path())
	go func() {
		defer func() { _ = f.Close() }()
		part, err := mw.CreateFormFile("file", fileName)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(part, f); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.CloseWithError(mw.Close())
	}()
	return pr, nil
}

func (c *Client) Upload(ctx context.Context, entity string, eid int, approved plan.ApprovedUploadPath) (map[string]any, error) {
	if !approved.Valid() {
		return nil, errors.New("refusing unapproved upload path")
	}
	c, err := c.unwrap()
	if err != nil {
		return nil, err
	}
	p, err := entityPath(entity, eid, "/uploads")
	if err != nil {
		return nil, err
	}
	tmpWriter := multipart.NewWriter(io.Discard)
	boundary := tmpWriter.Boundary()
	contentType := tmpWriter.FormDataContentType()

	body, err := openMultipartBody(approved, boundary)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()

	getBody := func() (io.ReadCloser, error) {
		return openMultipartBody(approved, boundary)
	}
	_, hdr, data, err := c.do(ctx, http.MethodPost, p, nil, contentType, body, getBody)
	if err != nil {
		return nil, err
	}
	var res map[string]any
	if err := decodeJSON(data, &res); err != nil || res == nil {
		if locID := idFromLocation(hdr); locID != "" {
			return map[string]any{"id": locID}, nil
		}
		return nil, errors.New("upload succeeded without JSON body or Location header")
	}
	return res, nil
}

func (c *Client) Download(ctx context.Context, entity string, eid, uid int) ([]byte, error) {
	validUID, err := frontmatter.ValidateID(uid)
	if err != nil {
		return nil, err
	}
	p, err := entityPath(entity, eid, fmt.Sprintf("/uploads/%d?format=binary", validUID))
	if err != nil {
		return nil, err
	}
	_, _, data, err := c.do(ctx, http.MethodGet, p, nil, "", nil, nil)
	return data, err
}

func (c *Client) AddTag(ctx context.Context, entity string, eid int, tag string) error {
	p, err := entityPath(entity, eid, "/tags")
	if err != nil {
		return err
	}
	_, _, err = c.doJSON(ctx, http.MethodPost, p, nil, map[string]any{"tag": tag})
	return err
}

func (c *Client) AddLink(ctx context.Context, entity string, eid int, targetEntity string, targetID int) error {
	validTarget, err := frontmatter.ValidateID(targetID)
	if err != nil {
		return err
	}
	p, err := entityPath(entity, eid, fmt.Sprintf("/%s_links/%d", targetEntity, validTarget))
	if err != nil {
		return err
	}
	_, _, err = c.doJSON(ctx, http.MethodPost, p, nil, map[string]any{})
	return err
}

func (c *Client) AddComment(ctx context.Context, entity string, eid int, text string) error {
	p, err := entityPath(entity, eid, "/comments")
	if err != nil {
		return err
	}
	_, _, err = c.doJSON(ctx, http.MethodPost, p, nil, map[string]any{"comment": text})
	return err
}

func (c *Client) catalog(ctx context.Context, teamID any, resource string) ([]map[string]any, error) {
	c, err := c.unwrap()
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%v|%s", teamID, resource)
	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, ok := c.catalogs[key]; ok {
		return cached, nil
	}
	_, data, err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/teams/%v/%s", teamID, resource), nil, nil)
	if err != nil {
		return nil, err
	}
	var res []map[string]any
	if err := decodeJSON(data, &res); err != nil {
		return nil, err
	}
	c.catalogs[key] = res
	return res, nil
}

func (c *Client) Categories(ctx context.Context, teamID any, entity string) ([]map[string]any, error) {
	resource := "resources_categories"
	if entity == "experiments" {
		resource = "experiments_categories"
	}
	return c.catalog(ctx, teamID, resource)
}

func (c *Client) Statuses(ctx context.Context, teamID any, entity string) ([]map[string]any, error) {
	resource := "items_status"
	if entity == "experiments" {
		resource = "experiments_status"
	}
	return c.catalog(ctx, teamID, resource)
}

func (c *Client) Search(ctx context.Context, entity string, params url.Values) ([]map[string]any, error) {
	_, data, err := c.doJSON(ctx, http.MethodGet, "/"+entity, params, nil)
	if err != nil {
		return nil, err
	}
	var res []map[string]any
	if err := decodeJSON(data, &res); err != nil {
		return nil, err
	}
	return res, nil
}
