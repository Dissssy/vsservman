// Package store is the staging area: every mod zip vsm has ever downloaded,
// kept by key so old versions are available for rollback, and linked into the
// server's Mods folder from here.
//
// Linking uses hard links, not symlinks: the server runs inside a Pelican
// (Docker) container that only sees its own volume, so a symlink pointing at
// a host path would dangle inside the container. Hard links need the store
// and the volume on the same filesystem; otherwise we fall back to copying.
package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type Store struct {
	Dir       string
	HTTP      *http.Client
	UserAgent string
	// Optional ownership for files placed in the server volume, so the
	// container user (Pelican default: 988) can manage them.
	UID, GID int
}

func New(dir string) *Store {
	return &Store{
		Dir:       dir,
		HTTP:      &http.Client{Timeout: 5 * time.Minute},
		UserAgent: "vsm/0.1 (vintage story server manager)",
		UID:       -1, GID: -1,
	}
}

// KeyForFile is the store key for a mod DB file id.
func KeyForFile(fileID int) string { return fmt.Sprintf("moddb/%d", fileID) }

// KeyForURL is the store key for an arbitrary URL.
func KeyForURL(u string) string {
	h := sha256.Sum256([]byte(u))
	return "url/" + hex.EncodeToString(h[:8])
}

// Path returns where a stored file lives.
func (s *Store) Path(key, filename string) string {
	return filepath.Join(s.Dir, filepath.FromSlash(key), safeName(filename))
}

// Fetch downloads url into the store under key unless already present, and
// returns the local path and the file's sha256. filename may be empty, in
// which case it is taken from the response.
func (s *Store) Fetch(ctx context.Context, url, key, filename string) (string, string, error) {
	if filename != "" {
		p := s.Path(key, filename)
		if _, err := os.Stat(p); err == nil {
			sum, err := hashFile(p)
			return p, sum, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", s.UserAgent)
	res, err := s.HTTP.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("download %s: %s", url, res.Status)
	}
	if filename == "" {
		filename = filenameFrom(res)
	}
	dst := s.Path(key, filename)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".dl-*")
	if err != nil {
		return "", "", err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), res.Body); err != nil {
		tmp.Close()
		return "", "", err
	}
	if err := tmp.Close(); err != nil {
		return "", "", err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", "", err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", "", err
	}
	return dst, hex.EncodeToString(h.Sum(nil)), nil
}

// Link places src into dir as name, replacing any existing file atomically.
func (s *Store) Link(src, dir, name string) error {
	dst := filepath.Join(dir, safeName(name))
	// Already linked: renaming a second link of the same file over it would
	// do nothing and leave the temporary link behind.
	if si, err := os.Stat(src); err == nil {
		if di, err := os.Stat(dst); err == nil && os.SameFile(si, di) {
			return nil
		}
	}
	tmp := filepath.Join(dir, ".vsm-"+safeName(name))
	_ = os.Remove(tmp)
	if err := os.Link(src, tmp); err != nil {
		if !errors.Is(err, syscall.EXDEV) && !errors.Is(err, os.ErrPermission) {
			return err
		}
		if err := copyFile(src, tmp); err != nil {
			return err
		}
	}
	if s.UID >= 0 || s.GID >= 0 {
		if err := os.Lchown(tmp, s.UID, s.GID); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return os.Rename(tmp, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func filenameFrom(res *http.Response) string {
	if cd := res.Header.Get("Content-Disposition"); cd != "" {
		if _, after, ok := strings.Cut(cd, "filename="); ok {
			if n := safeName(strings.Trim(strings.Split(after, ";")[0], `"' `)); n != "" {
				return n
			}
		}
	}
	if n := safeName(filepath.Base(res.Request.URL.Path)); n != "" && n != "." && n != "/" {
		return n
	}
	return "mod.zip"
}

// safeName strips any directory components so a hostile name can't escape.
func safeName(n string) string {
	n = filepath.Base(strings.ReplaceAll(n, "\\", "/"))
	if n == "." || n == ".." || n == "/" {
		return ""
	}
	return n
}
