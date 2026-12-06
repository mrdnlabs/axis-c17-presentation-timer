// Package vapix is a small VAPIX HTTP client: Basic auth by default, Digest
// when the device challenges for it, no redirects, bounded responses.
// On the device it talks to http://127.0.0.12 with D-Bus service-account
// credentials; from a laptop (hardware spike, remote dev) to https://<device>.
package vapix

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Credentials supplies a username and password.
type Credentials interface {
	Get(ctx context.Context) (user, pass string, err error)
	// Invalidate drops cached credentials after a 401 so the next Get refreshes them.
	Invalidate()
}

// Static credentials (laptop-side tools; values come from .env.devices).
type Static struct{ User, Pass string }

// Get implements Credentials.
func (s Static) Get(context.Context) (string, string, error) { return s.User, s.Pass, nil }

// Invalidate implements Credentials.
func (Static) Invalidate() {}

// Response is a completed request.
type Response struct {
	Status  int
	Header  http.Header
	Body    []byte
	Latency time.Duration
}

// Error describes a non-2xx response.
type Error struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *Error) Error() string {
	b := e.Body
	if len(b) > 300 {
		b = b[:300] + "…"
	}
	return fmt.Sprintf("%s %s: HTTP %d %s", e.Method, e.Path, e.Status, strings.TrimSpace(b))
}

// Client is safe for concurrent use.
type Client struct {
	base  string
	http  *http.Client
	creds Credentials

	mu     sync.Mutex
	digest *challenge
	nc     uint32
}

// Options configure a client.
type Options struct {
	Base     string // e.g. http://127.0.0.12 or https://192.0.2.10
	Creds    Credentials
	Timeout  time.Duration
	CAFile   string // PEM bundle to trust for https (device certificate or its CA)
	Insecure bool   // skip TLS verification (LAN-only, documented trust boundary)
}

// New returns a client.
func New(o Options) (*Client, error) {
	if o.Timeout <= 0 {
		o.Timeout = 4 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil // 127.0.0.12 must never go through a proxy
	tr.MaxIdleConnsPerHost = 4
	if strings.HasPrefix(o.Base, "https://") {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if o.CAFile != "" {
			pem, err := os.ReadFile(o.CAFile)
			if err != nil {
				return nil, err
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, errors.New("no certificates found in " + o.CAFile)
			}
			cfg.RootCAs = pool
		}
		cfg.InsecureSkipVerify = o.Insecure //nolint:gosec // explicit, documented opt-in for self-signed LAN devices
		tr.TLSClientConfig = cfg
	}
	return &Client{
		base:  strings.TrimRight(o.Base, "/"),
		creds: o.Creds,
		http: &http.Client{Transport: tr, Timeout: o.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// Base returns the base URL.
func (c *Client) Base() string { return c.base }

const maxBody = 2 << 20

// Do sends a request, authenticating as needed.
func (c *Client) Do(ctx context.Context, method, path string, body []byte, contentType string) (*Response, error) {
	for attempt := 0; attempt < 3; attempt++ {
		user, pass, err := c.creds.Get(ctx)
		if err != nil {
			return nil, fmt.Errorf("credentials: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		c.mu.Lock()
		if c.digest != nil {
			c.nc++
			req.Header.Set("Authorization", c.digest.authorize(user, pass, method, path, c.nc))
		} else {
			req.SetBasicAuth(user, pass)
		}
		c.mu.Unlock()
		start := time.Now()
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		r := &Response{Status: resp.StatusCode, Header: resp.Header, Body: b, Latency: time.Since(start)}
		if resp.StatusCode != http.StatusUnauthorized {
			return r, nil
		}
		ch := parseChallenge(resp.Header.Values("WWW-Authenticate"))
		c.mu.Lock()
		switch {
		case ch != nil && (c.digest == nil || ch.stale || ch.nonce != c.digest.nonce):
			c.digest, c.nc = ch, 0 // switch to (or refresh) digest
		case ch == nil && c.digest != nil:
			c.digest = nil // server now wants Basic
		default:
			c.creds.Invalidate() // same scheme rejected: credentials are wrong or expired
		}
		c.mu.Unlock()
		if attempt == 2 {
			return r, nil
		}
	}
	return nil, errors.New("authentication failed")
}

// JSON sends v (if non-nil) as JSON and decodes a 2xx JSON reply into out.
func (c *Client) JSON(ctx context.Context, method, path string, v, out any) (*Response, error) {
	var body []byte
	ct := ""
	if v != nil {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		body, ct = b, "application/json"
	}
	r, err := c.Do(ctx, method, path, body, ct)
	if err != nil {
		return nil, err
	}
	if r.Status < 200 || r.Status > 299 {
		return r, &Error{Method: method, Path: path, Status: r.Status, Body: string(r.Body)}
	}
	if out != nil && len(bytes.TrimSpace(r.Body)) > 0 {
		if err := json.Unmarshal(r.Body, out); err != nil {
			return r, fmt.Errorf("%s %s: decoding reply: %w", method, path, err)
		}
	}
	return r, nil
}

// Get performs a GET and returns the body for 2xx responses.
func (c *Client) Get(ctx context.Context, path string) (*Response, error) {
	r, err := c.Do(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return nil, err
	}
	if r.Status < 200 || r.Status > 299 {
		return r, &Error{Method: http.MethodGet, Path: path, Status: r.Status, Body: string(r.Body)}
	}
	return r, nil
}

// --- digest (RFC 7616) ---------------------------------------------------------

type challenge struct {
	realm, nonce, opaque, algorithm, qop string
	stale                                bool
}

func parseChallenge(headers []string) *challenge {
	for _, h := range headers {
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(h)), "digest ") {
			continue
		}
		p := parseParams(strings.TrimSpace(h)[7:])
		ch := &challenge{realm: p["realm"], nonce: p["nonce"], opaque: p["opaque"], algorithm: strings.ToUpper(p["algorithm"]), stale: strings.EqualFold(p["stale"], "true")}
		for _, q := range strings.Split(p["qop"], ",") {
			if strings.TrimSpace(q) == "auth" {
				ch.qop = "auth"
			}
		}
		if ch.algorithm == "" {
			ch.algorithm = "MD5"
		}
		return ch
	}
	return nil
}

func parseParams(s string) map[string]string {
	out := map[string]string{}
	for len(s) > 0 {
		s = strings.TrimLeft(s, " ,")
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = s[eq+1:]
		var val string
		if strings.HasPrefix(s, `"`) {
			end := 1
			for end < len(s) && s[end] != '"' {
				if s[end] == '\\' {
					end++
				}
				end++
			}
			if end > len(s) {
				end = len(s)
			}
			val = strings.ReplaceAll(s[1:end], `\"`, `"`)
			if end < len(s) {
				s = s[end+1:]
			} else {
				s = ""
			}
		} else {
			comma := strings.IndexByte(s, ',')
			if comma < 0 {
				val, s = s, ""
			} else {
				val, s = s[:comma], s[comma+1:]
			}
		}
		out[key] = strings.TrimSpace(val)
	}
	return out
}

func (ch *challenge) authorize(user, pass, method, uri string, nc uint32) string {
	var h func() hash.Hash = md5.New
	if strings.HasPrefix(ch.algorithm, "SHA-256") {
		h = sha256.New
	}
	sum := func(s string) string {
		x := h()
		x.Write([]byte(s))
		return hex.EncodeToString(x.Sum(nil))
	}
	var cb [8]byte
	_, _ = rand.Read(cb[:])
	cnonce := hex.EncodeToString(cb[:])
	ha1 := sum(user + ":" + ch.realm + ":" + pass)
	if strings.HasSuffix(ch.algorithm, "-SESS") {
		ha1 = sum(ha1 + ":" + ch.nonce + ":" + cnonce)
	}
	ha2 := sum(method + ":" + uri)
	ncs := fmt.Sprintf("%08x", nc)
	var resp string
	if ch.qop == "auth" {
		resp = sum(ha1 + ":" + ch.nonce + ":" + ncs + ":" + cnonce + ":auth:" + ha2)
	} else {
		resp = sum(ha1 + ":" + ch.nonce + ":" + ha2)
	}
	q := func(s string) string { return strings.ReplaceAll(s, `"`, `\"`) }
	v := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=%s, response="%s"`,
		q(user), q(ch.realm), q(ch.nonce), q(uri), ch.algorithm, resp)
	if ch.opaque != "" {
		v += fmt.Sprintf(`, opaque="%s"`, q(ch.opaque))
	}
	if ch.qop == "auth" {
		v += fmt.Sprintf(`, qop=auth, nc=%s, cnonce="%s"`, ncs, cnonce)
	}
	return v
}
