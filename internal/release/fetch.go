package release

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// fetchBaseURL is where chisel itself downloads a release from. It is a
// variable so that tests can serve their own.
var fetchBaseURL = "https://codeload.github.com/canonical/chisel-releases/tar.gz/refs/heads/"

// Limits on a fetched release. The real ones are a few hundred kilobytes and a
// couple of thousand entries.
var (
	fetchTimeout    = 60 * time.Second
	maxFetchBytes   = int64(64 << 20)
	maxFetchEntries = 20000
)

// nameExp is chisel's own pattern for a release name: <label>-<version>.
var nameExp = regexp.MustCompile(`^([a-z](?:-?[a-z0-9]){2,})-([0-9]+(?:\.?[0-9])+)$`)

// IsName reports whether s is shaped like a release name, as in ubuntu-24.04.
func IsName(s string) bool {
	return nameExp.MatchString(s)
}

// Fetch downloads the chisel release called name and unpacks it into a fresh
// temp directory, which cleanup removes. On error nothing is left behind.
func Fetch(ctx context.Context, name string) (dir string, cleanup func() error, err error) {
	if !IsName(name) {
		return "", nil, fmt.Errorf("%q is not a release name like ubuntu-24.04", name)
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fetchBaseURL+name, nil)
	if err != nil {
		return "", nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("cannot fetch release %s: %w", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusNotFound:
		return "", nil, fmt.Errorf("no release named %s in chisel-releases", name)
	default:
		return "", nil, fmt.Errorf("cannot fetch release %s: %s", name, resp.Status)
	}

	dir, err = os.MkdirTemp("", "chisel-release-fetch-*")
	if err != nil {
		return "", nil, err
	}
	err = unpack(&capped{r: resp.Body, left: maxFetchBytes}, dir)
	if err == nil {
		if _, statErr := os.Stat(filepath.Join(dir, "chisel.yaml")); statErr != nil {
			err = errors.New("it has no chisel.yaml")
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, fmt.Errorf("cannot unpack release %s: %w", name, err)
	}
	return dir, func() error { return os.RemoveAll(dir) }, nil
}

// capped reads from r and fails once more than left bytes have come through.
// It never hands the excess on: a reader that buffers would use it up before
// it saw the error.
type capped struct {
	r    io.Reader
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if int64(len(p)) > c.left+1 {
		p = p[:c.left+1]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return 0, errors.New("it is larger than a release can be")
	}
	return n, err
}

// unpack writes the files and directories of a gzipped tarball into dir,
// without the single top directory github wraps a branch in. Anything that is
// not a plain file or directory is refused: a release has nothing else, and a
// link is the one entry that could point outside dir.
func unpack(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	entries := 0
	left := &capped{r: tr, left: maxFetchBytes}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		// Github puts a pax global header first in every tarball.
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if entries++; entries > maxFetchEntries {
			return errors.New("it has more entries than a release can have")
		}
		rel, err := entryPath(h.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		dst := filepath.Join(dir, rel)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
				return err
			}
			// Exclusive, so no entry can overwrite another.
			f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, left)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("entry %q is neither a file nor a directory", h.Name)
		}
	}
}

// entryPath returns where under the unpack directory a tarball entry goes: its
// name without the first element, or "" for the top directory itself. The name
// is checked as written, before any cleaning could hide a "..".
func entryPath(name string) (string, error) {
	if strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("entry %q is absolute", name)
	}
	for _, elem := range strings.Split(name, "/") {
		if elem == ".." {
			return "", fmt.Errorf("entry %q leaves the release", name)
		}
	}
	_, rest, _ := strings.Cut(path.Clean(name), "/")
	return filepath.FromSlash(rest), nil
}
