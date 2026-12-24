// Package order builds the three orderings of a release series: releases
// concatenated, files grouped by path, and files grouped by content
// similarity. It also extracts the release trees for archivers that take
// directories.
package order

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// maxBytes bounds the total uncompressed size of the releases.
var maxBytes int64 = 8 << 30

// Entry is one member of a release tarball.
type Entry struct {
	Header  *tar.Header
	Data    []byte
	Version int
}

// key is the path without the release's top directory.
func (e Entry) key() string {
	_, rest, _ := strings.Cut(e.Header.Name, "/")
	return rest
}

// load reads the gzipped tarballs: it appends every uncompressed stream to
// concat and returns the members.
func load(tarballs []string, concat io.Writer) ([]Entry, error) {
	var entries []Entry
	var total, logical int64
	for version, p := range tarballs {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		limited := &io.LimitedReader{R: gz, N: maxBytes - total + 1}
		stream := io.TeeReader(limited, concat)
		tr := tar.NewReader(stream)
		for {
			h, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p, err)
			}
			if h.Typeflag == tar.TypeXGlobalHeader {
				continue
			}
			if !filepath.IsLocal(h.Name) {
				return nil, fmt.Errorf("%s: unsafe member name %q", p, h.Name)
			}
			// h.Size is the expanded size: a sparse member stores less than
			// it reads, so the bound on the stream does not cover it.
			if h.Size > maxBytes-logical {
				return nil, fmt.Errorf("releases exceed %d bytes", maxBytes)
			}
			logical += h.Size
			data, err := io.ReadAll(tr)
			if err != nil {
				return nil, fmt.Errorf("%s: member %q: %w", p, h.Name, err)
			}
			entries = append(entries, Entry{Header: h, Data: data, Version: version})
		}
		// The tar padding after the end marker belongs to the concatenation.
		if _, err := io.Copy(io.Discard, stream); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if limited.N <= 0 {
			return nil, fmt.Errorf("releases exceed %d bytes", maxBytes)
		}
		total = maxBytes + 1 - limited.N
	}
	return entries, nil
}

// ByPath sorts entries by path, then by version.
func ByPath(entries []Entry) []Entry {
	out := append([]Entry(nil), entries...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].key(), out[j].key()
		if a != b {
			return a < b
		}
		return out[i].Version < out[j].Version
	})
	return out
}

func writeTar(w io.Writer, entries []Entry) error {
	tw := tar.NewWriter(w)
	for _, e := range entries {
		if err := tw.WriteHeader(e.Header); err != nil {
			return fmt.Errorf("header of %q: %w", e.Header.Name, err)
		}
		if _, err := tw.Write(e.Data); err != nil {
			return fmt.Errorf("data of %q: %w", e.Header.Name, err)
		}
	}
	return tw.Close()
}

// writeTree extracts the regular files and directories under dir. Links are
// left out.
func writeTree(dir string, entries []Entry) error {
	for _, e := range entries {
		dest := filepath.Join(dir, filepath.FromSlash(path.Clean(e.Header.Name)))
		var err error
		switch e.Header.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(dest, 0o755)
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(dest), 0o755); err == nil {
				err = os.WriteFile(dest, e.Data, 0o644)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func create(p string, fill func(io.Writer) error) (err error) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return fill(f)
}

// Names of the orderings, which are also the input directories Build creates.
const (
	Version    = "version"
	Path       = "path"
	Similarity = "similarity"
	Tree       = "tree"
)

// Build writes, under out, one directory per ordering holding one tar, and the
// directory tree of the releases.
func Build(tarballs []string, out string) error {
	if len(tarballs) == 0 {
		return errors.New("no tarballs")
	}
	var entries []Entry
	err := create(filepath.Join(out, Version, Version+".tar"), func(w io.Writer) (err error) {
		entries, err = load(tarballs, w)
		return err
	})
	if err != nil {
		return err
	}
	byPath := ByPath(entries)
	for name, list := range map[string][]Entry{Path: byPath, Similarity: BySimilarity(byPath)} {
		err := create(filepath.Join(out, name, name+".tar"), func(w io.Writer) error { return writeTar(w, list) })
		if err != nil {
			return err
		}
	}
	// A tree left by an earlier build would be measured with this one.
	tree := filepath.Join(out, Tree)
	if err := os.RemoveAll(tree); err != nil {
		return err
	}
	return writeTree(tree, entries)
}
