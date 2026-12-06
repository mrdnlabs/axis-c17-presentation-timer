package vapix

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func md5hex(s string) string { h := md5.Sum([]byte(s)); return hex.EncodeToString(h[:]) }

// digestServer accepts only RFC 7616 MD5 Digest with qop=auth.
func digestServer(t *testing.T, user, pass string) *httptest.Server {
	const realm, nonce = "AXIS_ACCC8E", "abc123"
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if strings.HasPrefix(h, "Digest ") {
			p := parseParams(h[7:])
			ha1 := md5hex(user + ":" + realm + ":" + pass)
			ha2 := md5hex(r.Method + ":" + p["uri"])
			want := md5hex(ha1 + ":" + nonce + ":" + p["nc"] + ":" + p["cnonce"] + ":auth:" + ha2)
			if p["username"] == user && p["response"] == want && p["uri"] == r.URL.RequestURI() {
				fmt.Fprint(w, "OK")
				return
			}
		}
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=MD5, qop="auth"`, realm, nonce))
		w.WriteHeader(http.StatusUnauthorized)
	}))
}

func TestDigestNegotiation(t *testing.T) {
	srv := digestServer(t, "root", `p@ss"word`)
	defer srv.Close()
	c, _ := New(Options{Base: srv.URL, Creds: Static{User: "root", Pass: `p@ss"word`}})
	for i := 0; i < 3; i++ { // the cached challenge is reused with an increasing nc
		r, err := c.Get(context.Background(), "/axis-cgi/param.cgi?action=list&group=MediaClip")
		if err != nil || string(r.Body) != "OK" {
			t.Fatalf("attempt %d: %v %v", i, err, r)
		}
	}
	bad, _ := New(Options{Base: srv.URL, Creds: Static{User: "root", Pass: "wrong"}})
	if r, err := bad.Get(context.Background(), "/x"); err == nil || r.Status != http.StatusUnauthorized {
		t.Fatalf("wrong password must fail, got %v", err)
	}
}

func TestBasicAndNoRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "a" || p != "b" {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://198.51.100.1/steal", http.StatusFound)
			return
		}
		fmt.Fprint(w, "OK")
	}))
	defer srv.Close()
	c, _ := New(Options{Base: srv.URL, Creds: Static{User: "a", Pass: "b"}})
	if r, err := c.Get(context.Background(), "/ok"); err != nil || string(r.Body) != "OK" {
		t.Fatalf("basic: %v", err)
	}
	if r, _ := c.Do(context.Background(), http.MethodGet, "/redirect", nil, ""); r.Status != http.StatusFound {
		t.Fatalf("redirects must not be followed with credentials, got %d", r.Status)
	}
}

func TestParseParamsQuoted(t *testing.T) {
	p := parseParams(`realm="a, b", nonce="x\"y", qop="auth,auth-int", stale=TRUE`)
	if p["realm"] != "a, b" || p["nonce"] != `x"y` || p["qop"] != "auth,auth-int" || p["stale"] != "TRUE" {
		t.Fatalf("parsed %v", p)
	}
}
