package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/lczyk/assert"
)

type entry struct {
	name string
	kind byte
	body string
	link string
}

// tarball builds a gzipped tarball the way github does: a pax global header
// first, then the entries.
func tarball(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	assert.NoError(t, tw.WriteHeader(&tar.Header{
		Typeflag:   tar.TypeXGlobalHeader,
		Name:       "pax_global_header",
		PAXRecords: map[string]string{"comment": "0000000000000000000000000000000000000000"},
	}))
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: 0755, Linkname: e.link}
		if e.kind == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		assert.NoError(t, tw.WriteHeader(h))
		if e.kind == tar.TypeReg {
			_, err := tw.Write([]byte(e.body))
			assert.NoError(t, err)
		}
	}
	assert.NoError(t, tw.Close())
	assert.NoError(t, gz.Close())
	return buf.Bytes()
}

var goodRelease = []entry{
	{name: "chisel-releases-ubuntu-24.04/", kind: tar.TypeDir},
	{name: "chisel-releases-ubuntu-24.04/chisel.yaml", kind: tar.TypeReg, body: "format: v1\n"},
	{name: "chisel-releases-ubuntu-24.04/slices/", kind: tar.TypeDir},
	{name: "chisel-releases-ubuntu-24.04/slices/bash.yaml", kind: tar.TypeReg, body: "package: bash\n"},
}

// serve points Fetch at a local server and its temp files at a directory the
// test owns, which it returns.
func serve(t *testing.T, handler http.HandlerFunc) (tmp string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	old := fetchBaseURL
	fetchBaseURL = srv.URL + "/"
	t.Cleanup(func() { fetchBaseURL = old })
	tmp = t.TempDir()
	t.Setenv("TMPDIR", tmp)
	return tmp
}

func serveBody(t *testing.T, body []byte) (tmp string) {
	return serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	})
}

func assertNothingLeft(t *testing.T, tmp string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(tmp, "chisel-release-fetch-*"))
	assert.NoError(t, err)
	assert.Len(t, left, 0)
}

func TestIsName(t *testing.T) {
	for _, s := range []string{"ubuntu-24.04", "ubuntu-22.04", "ubuntu-26.10", "my-distro-1.0"} {
		assert.That(t, IsName(s), s)
	}
	for _, s := range []string{"", ".", "ubuntu", "Ubuntu-24.04", "ubuntu-24.04/", "ubuntu-24.04/x", "./ubuntu-24.04", "ubuntu-", "ubuntu-24.04#x"} {
		assert.That(t, !IsName(s), s)
	}
}

func TestFetchUnpacksWithoutTheTopDirectory(t *testing.T) {
	var asked string
	body := tarball(t, goodRelease)
	tmp := serve(t, func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		_, _ = w.Write(body)
	})

	dir, cleanup, err := Fetch(context.Background(), "ubuntu-24.04")
	assert.NoError(t, err)
	assert.Equal(t, asked, "/ubuntu-24.04")
	assert.Equal(t, filepath.Dir(dir), tmp)

	b, err := os.ReadFile(filepath.Join(dir, "chisel.yaml"))
	assert.NoError(t, err)
	assert.Equal(t, string(b), "format: v1\n")
	info, err := os.Stat(filepath.Join(dir, "slices", "bash.yaml"))
	assert.NoError(t, err)
	assert.Equal(t, info.Mode().Perm(), os.FileMode(0644))
	_, err = os.Stat(filepath.Join(dir, "pax_global_header"))
	assert.That(t, os.IsNotExist(err), "the pax global header was written out")

	assert.NoError(t, cleanup())
	assertNothingLeft(t, tmp)
}

func TestFetchRefusesWhatIsNotAName(t *testing.T) {
	tmp := serve(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("asked for %s", r.URL.Path)
	})
	_, _, err := Fetch(context.Background(), "../ubuntu-24.04")
	assert.Error(t, err, "not a release name")
	assertNothingLeft(t, tmp)
}

func TestFetchReportsTheStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{http.StatusNotFound, "no release named ubuntu-99.99 in chisel-releases"},
		{http.StatusUnauthorized, "no release named ubuntu-99.99 in chisel-releases"},
		{http.StatusInternalServerError, "500 Internal Server Error"},
	} {
		tmp := serve(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		})
		_, _, err := Fetch(context.Background(), "ubuntu-99.99")
		assert.Error(t, err, tc.want)
		assertNothingLeft(t, tmp)
	}
}

func TestFetchRefusesBadTarballs(t *testing.T) {
	top := "chisel-releases-ubuntu-24.04/"
	yaml := entry{name: top + "chisel.yaml", kind: tar.TypeReg, body: "format: v1\n"}
	good := tarball(t, goodRelease)
	for _, tc := range []struct {
		name string
		body []byte
		want string
	}{
		{"not gzip", []byte("<html>not found</html>"), "gzip"},
		{"cut short", good[:len(good)/2], "unexpected EOF"},
		{"no chisel.yaml", tarball(t, []entry{{name: top + "slices/a.yaml", kind: tar.TypeReg, body: "x"}}), "no chisel.yaml"},
		{"dot dot", tarball(t, []entry{yaml, {name: top + "../../x", kind: tar.TypeReg, body: "x"}}), "leaves the release"},
		{"dot dot that cleans away", tarball(t, []entry{yaml, {name: top + "slices/../x", kind: tar.TypeReg, body: "x"}}), "leaves the release"},
		{"absolute", tarball(t, []entry{yaml, {name: "/etc/x", kind: tar.TypeReg, body: "x"}}), "is absolute"},
		{"symlink", tarball(t, []entry{yaml, {name: top + "l", kind: tar.TypeSymlink, link: "/etc"}}), "neither a file nor a directory"},
		{"hard link", tarball(t, []entry{yaml, {name: top + "l", kind: tar.TypeLink, link: top + "chisel.yaml"}}), "neither a file nor a directory"},
		{"same path twice", tarball(t, []entry{yaml, yaml}), "file exists"},
		{"file under a file", tarball(t, []entry{yaml, {name: top + "chisel.yaml/x", kind: tar.TypeReg, body: "x"}}), "not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := serveBody(t, tc.body)
			_, _, err := Fetch(context.Background(), "ubuntu-24.04")
			assert.Error(t, err, tc.want)
			assertNothingLeft(t, tmp)
		})
	}
}

func TestFetchLimits(t *testing.T) {
	body := tarball(t, goodRelease)
	set := func(t *testing.T, bytes int64, entries int) {
		oldBytes, oldEntries := maxFetchBytes, maxFetchEntries
		maxFetchBytes, maxFetchEntries = bytes, entries
		t.Cleanup(func() { maxFetchBytes, maxFetchEntries = oldBytes, oldEntries })
	}
	t.Run("at the limits", func(t *testing.T) {
		set(t, int64(len(body)), len(goodRelease))
		tmp := serveBody(t, body)
		_, cleanup, err := Fetch(context.Background(), "ubuntu-24.04")
		assert.NoError(t, err)
		assert.NoError(t, cleanup())
		assertNothingLeft(t, tmp)
	})
	t.Run("body too large", func(t *testing.T) {
		set(t, int64(len(body))/2, len(goodRelease))
		tmp := serveBody(t, body)
		_, _, err := Fetch(context.Background(), "ubuntu-24.04")
		assert.Error(t, err, "larger than a release can be")
		assertNothingLeft(t, tmp)
	})
	t.Run("unpacked too large", func(t *testing.T) {
		big := tarball(t, append([]entry{{name: "top/big", kind: tar.TypeReg, body: string(make([]byte, 4096))}}, goodRelease...))
		set(t, 1024, 100)
		assert.That(t, len(big) < 1024, "the test tarball must compress under the limit")
		tmp := serveBody(t, big)
		_, _, err := Fetch(context.Background(), "ubuntu-24.04")
		assert.Error(t, err, "larger than a release can be")
		assertNothingLeft(t, tmp)
	})
	t.Run("too many entries", func(t *testing.T) {
		set(t, int64(len(body)), len(goodRelease)-1)
		tmp := serveBody(t, body)
		_, _, err := Fetch(context.Background(), "ubuntu-24.04")
		assert.Error(t, err, "more entries than a release can have")
		assertNothingLeft(t, tmp)
	})
}
