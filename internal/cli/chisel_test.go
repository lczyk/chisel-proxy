package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/lczyk/assert"
	"gopkg.in/yaml.v3"
)

// fakeChisel records its argv, proxy env, the release tree it was pointed at
// and that tree's chisel.yaml under out/<verb>/, then exits 3.
const fakeChisel = `#!/bin/sh
d="$FAKE_CHISEL_OUT/$1"
mkdir -p "$d"
printf '%s\n' "$@" > "$d/argv"
printf '%s\n' "$http_proxy" > "$d/proxy"
(cd "$3" && find . -type f | sort) > "$d/tree"
cp "$3/chisel.yaml" "$d/chisel.yaml"
exit 3
`

type seen struct {
	argv     []string
	proxy    string
	tree     string
	archives map[string]struct {
		Priority int `yaml:"priority"`
	}
	keys []string
}

func readSeen(t *testing.T, dir string) seen {
	t.Helper()
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		assert.NoError(t, err)
		return string(b)
	}
	var s seen
	s.argv = strings.Split(strings.TrimSpace(read("argv")), "\n")
	s.proxy = strings.TrimSpace(read("proxy"))
	s.tree = read("tree")
	var doc struct {
		Archives map[string]struct {
			Priority int `yaml:"priority"`
		} `yaml:"archives"`
		PublicKeys map[string]any `yaml:"public-keys"`
	}
	assert.NoError(t, yaml.Unmarshal([]byte(read("chisel.yaml")), &doc))
	s.archives = doc.Archives
	for k := range doc.PublicKeys {
		s.keys = append(s.keys, k)
	}
	return s
}

func TestChiselVerbsSeeSameSetup(t *testing.T) {
	tmp := t.TempDir()
	rel := filepath.Join(tmp, "release")
	assert.NoError(t, os.MkdirAll(filepath.Join(rel, "slices"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(rel, "chisel.yaml"), []byte(
		"format: v2\n\narchives:\n  ubuntu:\n    version: 24.04\n    components: [main]\n    suites: [noble]\n    priority: 20\n    public-keys: [ubuntu-key]\n\npublic-keys:\n  ubuntu-key:\n    id: \"0000000000000000\"\n    armor: |\n      placeholder\n"), 0644))
	pkgDir := filepath.Join(tmp, "demo")
	assert.NoError(t, os.MkdirAll(filepath.Join(pkgDir, "usr", "bin"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(pkgDir, "usr", "bin", "demo"), []byte("x"), 0755))
	slice := filepath.Join(tmp, "demo.yaml")
	assert.NoError(t, os.WriteFile(slice, []byte("package: demo\n"), 0644))

	script := filepath.Join(tmp, "chisel")
	assert.NoError(t, os.WriteFile(script, []byte(fakeChisel), 0755))
	out := filepath.Join(tmp, "out")
	t.Setenv("CHISEL", script)
	t.Setenv("FAKE_CHISEL_OUT", out)

	for _, verb := range []string{"cut", "info"} {
		code := Main([]string{verb, "--release", rel, pkgDir, slice, "--", "demo_bins"})
		assert.Equal(t, code, 3)
	}

	cut := readSeen(t, filepath.Join(out, "cut"))
	info := readSeen(t, filepath.Join(out, "info"))

	assert.Equal(t, cut.argv[0], "cut")
	assert.Equal(t, info.argv[0], "info")
	assert.EqualArrays(t, cut.argv[1:2], []string{"--release"})
	assert.EqualArrays(t, info.argv[1:2], []string{"--release"})
	assert.EqualArrays(t, cut.argv[3:], info.argv[3:])
	assert.NotEqual(t, cut.argv[2], rel)
	assert.NotEqual(t, info.argv[2], rel)

	assert.ContainsString(t, cut.proxy, "http://127.0.0.1:")
	assert.ContainsString(t, info.proxy, "http://127.0.0.1:")
	assert.Equal(t, cut.tree, info.tree)
	assert.ContainsString(t, info.tree, "./slices/demo.yaml")

	assert.Len(t, info.archives, 2)
	assert.Equal(t, cut.archives["chisel-proxy"].Priority, info.archives["chisel-proxy"].Priority)
	assert.Equal(t, cut.archives["ubuntu"].Priority, info.archives["ubuntu"].Priority)
	assert.Len(t, info.keys, 2)
}

func TestChiselVerbArgumentErrors(t *testing.T) {
	for _, verb := range []string{"cut", "info"} {
		t.Run(verb+" no forwarded args", func(t *testing.T) {
			assert.Equal(t, Main([]string{verb, "x.yaml"}), 2)
		})
		t.Run(verb+" release forwarded", func(t *testing.T) {
			assert.Equal(t, Main([]string{verb, "x.yaml", "--", "a_b", "--release=/r"}), 2)
		})
		t.Run(verb+" arch forwarded", func(t *testing.T) {
			assert.Equal(t, Main([]string{verb, "x.yaml", "--", "a_b", "--arch", "amd64"}), 2)
			assert.Equal(t, Main([]string{verb, "x.yaml", "--", "a_b", "--arch=amd64"}), 2)
		})
	}
	t.Run("info arch", func(t *testing.T) {
		assert.Equal(t, Main([]string{"info", "--arch", "amd64", "x.yaml", "--", "a_b"}), 2)
	})
}

func TestCheckOwnedFlags(t *testing.T) {
	assert.NoError(t, checkOwnedFlags("cut", flags{arch: "arm64"}, []string{"a_b", "--root", "/r"}))
	assert.NoError(t, checkOwnedFlags("info", flags{}, []string{"a_b", "--archive"}))
	assert.Error(t, checkOwnedFlags("info", flags{arch: "arm64"}, nil), "chisel info has no --arch")
	assert.Error(t, checkOwnedFlags("info", flags{}, []string{"--arch=arm64"}), "chisel info has no --arch")
	assert.Error(t, checkOwnedFlags("cut", flags{}, []string{"--arch", "arm64"}), "put it before '--'")
	assert.Error(t, checkOwnedFlags("info", flags{}, []string{"--release", "/r"}), "put it before '--'")
}

func TestCutForwardsArchOnlyWhenGiven(t *testing.T) {
	tmp := t.TempDir()
	rel := filepath.Join(tmp, "release")
	assert.NoError(t, os.MkdirAll(rel, 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(rel, "chisel.yaml"), []byte(
		"format: v2\n\narchives:\n  ubuntu:\n    version: 24.04\n    components: [main]\n    suites: [noble]\n    priority: 20\n    public-keys: [ubuntu-key]\n\npublic-keys:\n  ubuntu-key:\n    id: \"0000000000000000\"\n    armor: |\n      placeholder\n"), 0644))
	slice := filepath.Join(tmp, "demo.yaml")
	assert.NoError(t, os.WriteFile(slice, []byte("package: demo\n"), 0644))
	script := filepath.Join(tmp, "chisel")
	assert.NoError(t, os.WriteFile(script, []byte(fakeChisel), 0755))
	t.Setenv("CHISEL", script)

	for _, tc := range []struct {
		flags []string
		want  []string
	}{
		{nil, []string{"demo_bins"}},
		{[]string{"--arch", "arm64"}, []string{"--arch", "arm64", "demo_bins"}},
	} {
		out := t.TempDir()
		t.Setenv("FAKE_CHISEL_OUT", out)
		args := append(append([]string{"cut", "--release", rel}, tc.flags...), slice, "--", "demo_bins")
		assert.Equal(t, Main(args), 3)
		s := readSeen(t, filepath.Join(out, "cut"))
		assert.EqualArrays(t, s.argv[3:], tc.want)
	}
}

// A caller with no checkout: a named directory, a slices file and a key, run
// from a directory with no chisel.yaml. Chisel must get a release that holds
// the proxy archive alone, and nothing may be fetched for it.
func TestCutWithoutReleaseUsesProxyArchiveAlone(t *testing.T) {
	tmp := t.TempDir()
	pkgDir := filepath.Join(tmp, "rootfs")
	assert.NoError(t, os.MkdirAll(filepath.Join(pkgDir, "x"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(pkgDir, "x", "f"), []byte("x"), 0644))
	slice := filepath.Join(tmp, "lt.yaml")
	assert.NoError(t, os.WriteFile(slice, []byte("package: lt\n\narchive: chisel-proxy\n\nslices:\n  all:\n    contents:\n      /x/f:\n"), 0644))
	key := filepath.Join(tmp, "key")
	cwd := filepath.Join(tmp, "cwd")
	assert.NoError(t, os.MkdirAll(cwd, 0755))
	t.Chdir(cwd)

	script := filepath.Join(tmp, "chisel")
	assert.NoError(t, os.WriteFile(script, []byte(fakeChisel), 0755))
	out := filepath.Join(tmp, "out")
	t.Setenv("CHISEL", script)
	t.Setenv("FAKE_CHISEL_OUT", out)

	dst := filepath.Join(tmp, "dst")
	code := Main([]string{"cut", "--key", key, "lt=" + pkgDir, slice, "--", "--root", dst, "lt_all"})
	assert.Equal(t, code, 3)

	s := readSeen(t, filepath.Join(out, "cut"))
	assert.EqualArrays(t, s.argv[3:], []string{"--root", dst, "lt_all"})
	assert.Len(t, s.archives, 1)
	_, ok := s.archives["chisel-proxy"]
	assert.That(t, ok, "the proxy archive is missing")
	assert.ContainsString(t, s.tree, "./slices/lt.yaml")
	_, err := os.Stat(key)
	assert.NoError(t, err)
}

func TestResolveRelease(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	assert.NoError(t, os.MkdirAll(filepath.Join(tmp, "checkout"), 0755))
	assert.NoError(t, os.MkdirAll(filepath.Join(tmp, "ubuntu-22.04"), 0755))
	assert.NoError(t, os.WriteFile(filepath.Join(tmp, "file"), nil, 0644))
	assert.NoError(t, os.WriteFile(filepath.Join(tmp, "ubuntu-20.04"), nil, 0644))
	assert.NoError(t, os.Symlink("checkout", filepath.Join(tmp, "link")))

	for _, tc := range []struct {
		value string
		want  releaseKind
		err   string
	}{
		{value: "", want: releaseSynthetic},
		{value: ".", want: releaseDir},
		{value: "checkout", want: releaseDir},
		{value: "./checkout", want: releaseDir},
		{value: filepath.Join(tmp, "checkout"), want: releaseDir},
		{value: "link", want: releaseDir},
		{value: "ubuntu-22.04", want: releaseDir},
		{value: "ubuntu-22.04/", want: releaseDir},
		{value: "ubuntu-24.04", want: releaseName},
		{value: "file", err: "not a directory"},
		{value: "ubuntu-20.04", err: "not a directory"},
		{value: "ubuntu-20.04/x", err: "not a directory"},
		{value: "missing", err: "no such directory, and not a release name"},
		{value: "missing/ubuntu-24.04", err: "no such directory, and not a release name"},
		{value: "./ubuntu-24.04", err: "no such directory, and not a release name"},
		{value: "ubuntu-24.04/", err: "no such directory, and not a release name"},
		{value: "ubuntu", err: "no such directory, and not a release name"},
		{value: "Ubuntu-24.04", err: "no such directory, and not a release name"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			got, err := resolveRelease(tc.value, os.Stat)
			if tc.err != "" {
				assert.Error(t, err, tc.err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, got, tc.want)
		})
	}

	t.Run("a checkout in the working directory", func(t *testing.T) {
		assert.NoError(t, os.WriteFile(filepath.Join(tmp, "chisel.yaml"), nil, 0644))
		got, err := resolveRelease("", os.Stat)
		assert.NoError(t, err)
		assert.Equal(t, got, releaseHere)
	})

	// Only a path known to be absent may be downloaded.
	t.Run("a path that cannot be examined", func(t *testing.T) {
		denied := func(string) (fs.FileInfo, error) {
			return nil, &fs.PathError{Op: "stat", Path: "ubuntu-24.04", Err: syscall.EACCES}
		}
		_, err := resolveRelease("ubuntu-24.04", denied)
		assert.Error(t, err, "permission denied")
	})
}

func TestCutFetchesANamedRelease(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	slice := filepath.Join(tmp, "demo.yaml")
	assert.NoError(t, os.WriteFile(slice, []byte("package: demo\n"), 0644))
	script := filepath.Join(tmp, "chisel")
	assert.NoError(t, os.WriteFile(script, []byte(fakeChisel), 0755))
	out := filepath.Join(tmp, "out")
	t.Setenv("CHISEL", script)
	t.Setenv("FAKE_CHISEL_OUT", out)

	fetched := filepath.Join(tmp, "fetched")
	var asked []string
	old := fetchRelease
	t.Cleanup(func() { fetchRelease = old })
	fetchRelease = func(_ context.Context, name string) (string, func() error, error) {
		asked = append(asked, name)
		if name != "ubuntu-24.04" {
			return "", nil, errors.New("no release named " + name)
		}
		assert.NoError(t, os.MkdirAll(filepath.Join(fetched, "slices"), 0755))
		assert.NoError(t, os.WriteFile(filepath.Join(fetched, "slices", "bash.yaml"), []byte("package: bash\n"), 0644))
		assert.NoError(t, os.WriteFile(filepath.Join(fetched, "chisel.yaml"), []byte(
			"format: v2\n\narchives:\n  ubuntu:\n    version: 24.04\n    components: [main]\n    suites: [noble]\n    priority: 20\n    public-keys: [ubuntu-key]\n\npublic-keys:\n  ubuntu-key:\n    id: \"0000000000000000\"\n    armor: |\n      placeholder\n"), 0644))
		return fetched, func() error { return os.RemoveAll(fetched) }, nil
	}

	for _, verb := range []string{"cut", "info"} {
		assert.Equal(t, Main([]string{verb, "--release", "ubuntu-24.04", slice, "--", "demo_bins"}), 3)
		s := readSeen(t, filepath.Join(out, verb))
		assert.NotEqual(t, s.argv[2], fetched)
		assert.Len(t, s.archives, 2)
		assert.ContainsString(t, s.tree, "./slices/bash.yaml")
		assert.ContainsString(t, s.tree, "./slices/demo.yaml")
		_, err := os.Stat(fetched)
		assert.That(t, os.IsNotExist(err), "the fetched release was left behind")
	}

	// A directory of that name wins, and nothing is fetched.
	asked = nil
	assert.NoError(t, os.MkdirAll(filepath.Join(tmp, "ubuntu-24.04"), 0755))
	assert.Equal(t, Main([]string{"cut", "--release", "ubuntu-24.04", slice, "--", "demo_bins"}), 1)
	assert.Len(t, asked, 0)

	// A failed fetch never reaches chisel.
	assert.NoError(t, os.RemoveAll(out))
	assert.Equal(t, Main([]string{"cut", "--release", "ubuntu-99.99", slice, "--", "demo_bins"}), 1)
	assert.EqualArrays(t, asked, []string{"ubuntu-99.99"})
	_, err := os.Stat(out)
	assert.That(t, os.IsNotExist(err), "chisel ran after a failed fetch")
}
