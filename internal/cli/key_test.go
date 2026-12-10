package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lczyk/assert"
)

func TestKeySignerCreatesThenReuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.asc")
	first, err := keySigner(path)
	assert.NoError(t, err)
	fi, err := os.Stat(path)
	assert.NoError(t, err)
	assert.Equal(t, fi.Mode().Perm(), os.FileMode(0600))

	second, err := keySigner(path)
	assert.NoError(t, err)
	assert.Equal(t, second.KeyID(), first.KeyID())

	a, err := newArchive("chisel-proxy", "amd64", nil, path)
	assert.NoError(t, err)
	assert.Equal(t, a.KeyID(), first.KeyID())
	entries, err := os.ReadDir(filepath.Dir(path))
	assert.NoError(t, err)
	assert.Len(t, entries, 1)
}

func TestKeySignerRefusesBadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.asc")
	assert.NoError(t, os.WriteFile(path, []byte("not a key\n"), 0600))
	_, err := keySigner(path)
	assert.Error(t, err, assert.AnyError)
	b, err := os.ReadFile(path)
	assert.NoError(t, err)
	assert.Equal(t, string(b), "not a key\n")
}

func TestKeySignerRefusesDanglingLink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key.asc")
	assert.NoError(t, os.Symlink(filepath.Join(dir, "gone"), path))
	_, err := keySigner(path)
	assert.Error(t, err, assert.AnyError)
}
