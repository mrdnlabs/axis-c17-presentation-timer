// Package store persists small JSON documents atomically in the app's
// localdata directory and keeps a bounded audit log.
package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Dir is a directory of JSON documents. Safe for concurrent use.
type Dir struct {
	mu   sync.Mutex
	path string
}

// Open creates (0700) and returns the directory.
func Open(path string) (*Dir, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, err
	}
	return &Dir{path: path}, nil
}

// Path returns the directory path.
func (d *Dir) Path() string { return d.path }

func (d *Dir) file(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("invalid document name %q", name)
	}
	return filepath.Join(d.path, name), nil
}

// Load reads name into v. If the primary file is missing or corrupt it falls
// back to name.bak. found is false when neither exists.
func (d *Dir) Load(name string, v any) (found bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p, err := d.file(name)
	if err != nil {
		return false, err
	}
	var firstErr error
	for _, candidate := range []string{p, p + ".bak"} {
		b, rerr := os.ReadFile(candidate)
		if errors.Is(rerr, fs.ErrNotExist) {
			continue
		}
		if rerr == nil {
			if jerr := json.Unmarshal(b, v); jerr == nil {
				return true, nil
			} else if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", filepath.Base(candidate), jerr)
			}
		} else if firstErr == nil {
			firstErr = rerr
		}
	}
	return false, firstErr
}

// Save writes v atomically: temp file, fsync, keep the previous version as
// name.bak, rename into place, fsync the directory.
func (d *Dir) Save(name string, v any, perm os.FileMode) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	p, err := d.file(name)
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if err := f.Chmod(perm); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(p); err == nil {
		if err := os.Rename(p, p+".bak"); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	if dir, err := os.Open(d.path); err == nil {
		_ = dir.Sync() // best effort; not supported on every platform
		dir.Close()
	}
	return nil
}

// Audit is a bounded JSON-lines log: one active file plus one rotated file.
type Audit struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	recent   []json.RawMessage
	keep     int
}

// OpenAudit opens (creating) the audit log in dir.
func OpenAudit(dir *Dir, maxBytes int64, keep int) *Audit {
	a := &Audit{path: filepath.Join(dir.path, "audit.jsonl"), maxBytes: maxBytes, keep: keep}
	a.recent = a.readTail(keep)
	return a
}

// Append writes one record. Errors are returned but never fatal to callers.
func (a *Audit) Append(rec any) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.recent = append(a.recent, b)
	if len(a.recent) > a.keep {
		a.recent = a.recent[len(a.recent)-a.keep:]
	}
	if st, err := os.Stat(a.path); err == nil && st.Size()+int64(len(b)) > a.maxBytes {
		_ = os.Rename(a.path, strings.TrimSuffix(a.path, ".jsonl")+".1.jsonl")
	}
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// Recent returns up to n most recent records, newest last.
func (a *Audit) Recent(n int) []json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n <= 0 || n > len(a.recent) {
		n = len(a.recent)
	}
	return append([]json.RawMessage(nil), a.recent[len(a.recent)-n:]...)
}

func (a *Audit) readTail(n int) []json.RawMessage {
	var out []json.RawMessage
	for _, p := range []string{strings.TrimSuffix(a.path, ".jsonl") + ".1.jsonl", a.path} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) > 0 && json.Valid(line) {
				out = append(out, append(json.RawMessage(nil), line...))
			}
		}
		f.Close()
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}
