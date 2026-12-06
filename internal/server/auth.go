package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"

	"c17timer/internal/engine"
)

// Scopes are the reverse-proxy path segments; AXIS OS Apache enforces the
// matching access level before a request reaches this process.
var scopeRoles = map[string]engine.Role{
	"admin":  engine.RoleAdmin,
	"op":     engine.RoleOperator,
	"view":   engine.RoleViewer,
	"public": engine.RolePublic,
}

// DevUser is a development-only account used when no Apache sits in front.
type DevUser struct {
	Name     string `json:"name"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

// LoadDevUsers reads a JSON file {"users":[{name,password,role}]}.
func LoadDevUsers(path string) ([]DevUser, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Users []DevUser `json:"users"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	for _, u := range doc.Users {
		if _, ok := scopeRoles[u.Role]; !ok && u.Role != "operator" && u.Role != "viewer" {
			return nil, errors.New("dev user " + u.Name + ": role must be admin, operator or viewer")
		}
	}
	return doc.Users, nil
}

func roleOf(name string) engine.Role {
	switch name {
	case "admin":
		return engine.RoleAdmin
	case "operator", "op":
		return engine.RoleOperator
	case "viewer", "view":
		return engine.RoleViewer
	}
	return engine.RoleNone
}

// devAuthorize emulates Apache's access check in development mode.
func (s *Server) devAuthorize(w http.ResponseWriter, r *http.Request, need engine.Role) (string, bool) {
	if len(s.opt.DevUsers) == 0 || need <= engine.RolePublic {
		return "", true
	}
	user, pass, ok := r.BasicAuth()
	if ok {
		for _, u := range s.opt.DevUsers {
			if subtle.ConstantTimeCompare([]byte(u.Name), []byte(user)) == 1 && subtle.ConstantTimeCompare([]byte(u.Password), []byte(pass)) == 1 {
				if roleOf(u.Role) >= need {
					return u.Name, true
				}
				http.Error(w, "forbidden for this account", http.StatusForbidden)
				return "", false
			}
		}
	}
	w.Header().Set("WWW-Authenticate", `Basic realm="c17timer (development)"`)
	http.Error(w, "authentication required", http.StatusUnauthorized)
	return "", false
}

// usernameFromHeader extracts the account name Apache authenticated, when the
// Authorization header is forwarded. It is used only to attribute audit
// records; the password is never decoded beyond the username.
func usernameFromHeader(h string) string {
	switch {
	case strings.HasPrefix(h, "Basic "):
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(h, "Basic "))
		if err != nil {
			return ""
		}
		user, _, _ := strings.Cut(string(raw), ":")
		return clean(user, 64)
	case strings.HasPrefix(h, "Digest "):
		for _, part := range strings.Split(strings.TrimPrefix(h, "Digest "), ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
			if ok && strings.EqualFold(k, "username") {
				return clean(strings.Trim(v, `"`), 64)
			}
		}
	}
	return ""
}

// clean keeps printable characters and bounds length (header values are untrusted).
func clean(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r != 0x7f && b.Len() < max {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func newToken() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// requestHost is the host the browser used: X-Forwarded-Host from Apache when
// present (the app only listens on loopback), else Host.
func requestHost(r *http.Request) string {
	if fh := r.Header.Get("X-Forwarded-Host"); fh != "" {
		return strings.TrimSpace(strings.Split(fh, ",")[0])
	}
	return r.Host
}

// originAllowed implements the Origin check required for browser writes and
// for MCP (DNS-rebinding protection). A missing Origin is allowed (non-browser
// clients); a present Origin must match the request host or an allowed origin.
func (s *Server) originAllowed(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	if o == "null" {
		return false
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	for _, a := range s.opt.AllowedOrigins {
		if strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(o, "/")) {
			return true
		}
	}
	return strings.EqualFold(u.Host, requestHost(r))
}
