// Package corpus reads the manifest of the measurement corpus, fetches its
// files and verifies their size and SHA-256.
package corpus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// File is one corpus file.
type File struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest lists the corpus files in version order.
type Manifest struct {
	Files []File `json:"files"`
}

// maxUnpinned bounds a download whose size is not known yet.
const maxUnpinned = 1 << 30

// Load reads and validates a manifest.
func Load(path string) (Manifest, error) {
	var m Manifest
	raw, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("%s: %w", path, err)
	}
	if len(m.Files) == 0 {
		return m, fmt.Errorf("%s: no files", path)
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		if err := checkName(f.Name); err != nil {
			return m, err
		}
		if seen[f.Name] {
			return m, fmt.Errorf("%s: duplicate name %q", path, f.Name)
		}
		seen[f.Name] = true
		if f.URL == "" {
			return m, fmt.Errorf("%s: %s has no url", path, f.Name)
		}
	}
	return m, nil
}

// Save writes a manifest.
func Save(path string, m Manifest) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return errors.Join(enc.Encode(m), f.Close())
}

func checkName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("unsafe file name %q", name)
	}
	return nil
}

// Sum returns the size and hex SHA-256 of a file.
func Sum(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// Verify checks a file on disk against its pinned size and digest.
func Verify(dir string, f File) error {
	n, sum, err := Sum(filepath.Join(dir, f.Name))
	if err != nil {
		return err
	}
	return match(f, n, sum)
}

func match(f File, n int64, sum string) error {
	if n != f.Size || sum != f.SHA256 {
		return fmt.Errorf("%s: have size %d sha256 %s, manifest says %d %s", f.Name, n, sum, f.Size, f.SHA256)
	}
	return nil
}

// download fetches f into dest. A pinned file takes its name only once its
// size and digest match.
func download(ctx context.Context, c *http.Client, f File, dest string, limit int64) error {
	url := f.URL
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".part-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, limit+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("%s: more than %d bytes", url, limit)
	}
	if f.SHA256 != "" {
		if err := match(f, n, hex.EncodeToString(h.Sum(nil))); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), dest)
}

// Fetch downloads every missing file into dir and verifies all of them. A
// present file that does not match is an error, never silently replaced. When
// pin is true, entries with an empty digest get their size and digest recorded
// in the returned manifest instead of being checked.
func Fetch(ctx context.Context, c *http.Client, m Manifest, dir string, pin bool, log io.Writer) (Manifest, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return m, err
	}
	out := Manifest{Files: append([]File(nil), m.Files...)}
	for i, f := range out.Files {
		unpinned := f.SHA256 == ""
		if unpinned && !pin {
			return m, fmt.Errorf("%s: manifest has no sha256 (use pin)", f.Name)
		}
		dest := filepath.Join(dir, f.Name)
		_, err := os.Stat(dest)
		if errors.Is(err, fs.ErrNotExist) {
			limit := f.Size
			if unpinned {
				limit = maxUnpinned
			}
			if err := download(ctx, c, f, dest, limit); err != nil {
				return m, err
			}
		} else if err != nil {
			return m, err
		}
		if unpinned {
			if f.Size, f.SHA256, err = Sum(dest); err != nil {
				return m, err
			}
			out.Files[i] = f
		} else if err := Verify(dir, f); err != nil {
			return m, err
		}
		fmt.Fprintf(log, "ok %s %d %s\n", f.Name, f.Size, f.SHA256)
	}
	return out, nil
}
