package bin

import (
	"archive/tar"
	"bytes"
	"crypto/sha3"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/ulikunitz/xz"
)

func TestFromDirTarXZRoundTrip(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "demo-hello")
	assert.NoError(t, os.MkdirAll(filepath.Join(pkgDir, "usr", "bin"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(pkgDir, "usr", "bin", "demo-hello"), []byte("hi"), 0755))

	b, err := FromDir(pkgDir, Defaults{Arch: "amd64", Version: "1.0"})
	assert.NoError(t, err)
	assert.Equal(t, b.Name, "demo-hello")
	assert.Equal(t, b.Arch, "amd64")
	assert.EqualArrays(t, b.Files, []string{"/usr/bin/demo-hello"})

	sum := sha3.Sum384(b.TarXZ)
	assert.Equal(t, b.SHA3384, hex.EncodeToString(sum[:]))

	xr, err := xz.NewReader(bytes.NewReader(b.TarXZ))
	assert.NoError(t, err)
	tr := tar.NewReader(xr)
	found := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		assert.NoError(t, err)
		if h.Name == "./usr/bin/demo-hello" {
			found = true
		}
	}
	assert.That(t, found, "tarball missing ./usr/bin/demo-hello")
}

func TestStoreServesResolveAndDownload(t *testing.T) {
	b := &Bin{
		Name: "demo-hello", Version: "1.0", Arch: "amd64",
		TarXZ: []byte("xzbytes"), SHA3384: "deadbeef", Size: 7,
	}
	s, err := NewStore([]*Bin{b})
	assert.NoError(t, err)

	resolve := func(host, name string) (*httptest.ResponseRecorder, *http.Request, bool) {
		body := `{"packages":[{"instance-key":"k","namespace":"bin","name":"` + name +
			`","channel":"1.0/stable","os":"ubuntu-24.04","architecture":"amd64"}]}`
		req := httptest.NewRequest("POST", "https://"+host+"/v2/revisions/resolve", strings.NewReader(body))
		rec := httptest.NewRecorder()
		return rec, req, s.Serve(rec, req)
	}

	// The download is offered on whichever host was asked: chisel refuses any
	// other.
	for _, host := range s.Hosts() {
		rec, _, ok := resolve(host, "demo-hello")
		assert.That(t, ok, "resolve not answered")
		var resp resolveResponse
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Len(t, resp.PackageResults, 1)
		r := resp.PackageResults[0]
		assert.Equal(t, r.InstanceKey, "k")
		assert.Equal(t, r.Status, "ok")
		assert.Equal(t, r.Result.Revision.Version, "1.0")
		assert.Equal(t, r.Result.Revision.Download.SHA3384, "deadbeef")
		url := r.Result.Revision.Download.URL
		assert.ContainsString(t, url, "https://"+host+"/")

		rec = httptest.NewRecorder()
		assert.That(t, s.Serve(rec, httptest.NewRequest("GET", url, nil)), "download not answered")
		assert.EqualArrays(t, rec.Body.Bytes(), b.TarXZ)
	}

	// A package that is not ours is left for the real store, body intact.
	rec, req, ok := resolve(APIHost, "nope")
	assert.That(t, !ok, "foreign resolve answered")
	assert.Equal(t, rec.Body.Len(), 0)
	left, err := io.ReadAll(req.Body)
	assert.NoError(t, err)
	assert.ContainsString(t, string(left), `"name":"nope"`)

	assert.That(t, !s.Serve(httptest.NewRecorder(),
		httptest.NewRequest("GET", "https://"+APIHost+"/api/v1/bins/download/nope.bin", nil)), "foreign download answered")
}

func TestStoreRejectsDuplicateBins(t *testing.T) {
	_, err := NewStore([]*Bin{{Name: "a"}, {Name: "a"}})
	assert.Error(t, err, assert.AnyError)
}
