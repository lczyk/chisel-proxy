package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/chisel-proxy/pkg/deb"
)

func TestBuildInputsClassifies(t *testing.T) {
	dir := t.TempDir()

	// a deb payload dir
	pkgDir := filepath.Join(dir, "demo")
	assert.NoError(t, os.MkdirAll(filepath.Join(pkgDir, "usr", "bin"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(pkgDir, "usr", "bin", "demo"), []byte("x"), 0755))

	// a bin payload dir (bin- prefix)
	binDir := filepath.Join(dir, "bin-alpha")
	assert.NoError(t, os.MkdirAll(filepath.Join(binDir, "usr", "bin"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(binDir, "usr", "bin", "alpha"), []byte("x"), 0755))

	// a prebuilt bin tarball
	tarxz := filepath.Join(dir, "bin-beta.TAR.XZ")
	assert.NoError(t, os.WriteFile(tarxz, []byte("not-really-xz-but-fine-for-classification"), 0644))

	// a slice
	slice := filepath.Join(dir, "demo.yaml")
	assert.NoError(t, os.WriteFile(slice, []byte("package: demo\n"), 0644))

	pkgs, bins, slices, err := buildInputs([]string{pkgDir, binDir, tarxz, slice},
		deb.Defaults{Arch: "amd64", Version: "1.0"})
	assert.NoError(t, err)
	assert.Len(t, pkgs, 1)
	assert.Equal(t, pkgs[0].Name, "demo")
	assert.Len(t, bins, 2)
	assert.Equal(t, bins[0].Name, "alpha")
	assert.Equal(t, bins[1].Name, "beta")
	assert.EqualArrays(t, slices, []string{slice})
}

func TestBuildInputsRejectsTarGz(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "x.tar.gz")
	assert.NoError(t, os.WriteFile(f, []byte("x"), 0644))
	_, _, _, err := buildInputs([]string{f}, deb.Defaults{})
	assert.Error(t, err, assert.AnyError)
}

func TestBuildInputsRejectsUnknownExtension(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "x.txt")
	assert.NoError(t, os.WriteFile(f, []byte("x"), 0644))
	_, _, _, err := buildInputs([]string{f}, deb.Defaults{})
	assert.Error(t, err, assert.AnyError)
}

func TestBuildInputsNamedDir(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "rootfs1")
	assert.NoError(t, os.MkdirAll(filepath.Join(pkgDir, "etc"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(pkgDir, "etc", "x"), []byte("x"), 0644))

	pkgs, _, _, err := buildInputs([]string{"rootfs=" + pkgDir}, deb.Defaults{Arch: "amd64"})
	assert.NoError(t, err)
	assert.Len(t, pkgs, 1)
	assert.Equal(t, pkgs[0].Name, "rootfs")

	// A path that exists is taken whole, '=' and all.
	eqDir := filepath.Join(dir, "a=b")
	assert.NoError(t, os.MkdirAll(eqDir, 0755))
	pkgs, _, _, err = buildInputs([]string{eqDir}, deb.Defaults{Arch: "amd64"})
	assert.NoError(t, err)
	assert.Equal(t, pkgs[0].Name, "a=b")
}

func TestBuildInputsNamedDirRefuses(t *testing.T) {
	dir := t.TempDir()
	sliceFile := filepath.Join(dir, "x.yaml")
	assert.NoError(t, os.WriteFile(sliceFile, []byte("package: x\n"), 0644))
	ctl := filepath.Join(dir, "p")
	assert.NoError(t, os.MkdirAll(filepath.Join(ctl, "DEBIAN"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(ctl, "DEBIAN", "control"), []byte("Package: other\n"), 0644))

	for _, in := range []string{
		"rootfs=" + sliceFile,     // not a directory
		"rootfs=" + ctl,           // DEBIAN/control disagrees
		"rootfs=" + dir + "/nope", // missing
		"Bad_Name=" + ctl,         // not a package name, so a missing path
	} {
		_, _, _, err := buildInputs([]string{in}, deb.Defaults{Arch: "amd64"})
		assert.That(t, err != nil, in+": want an error")
	}
}
