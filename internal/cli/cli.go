// Package cli parses arguments and runs the chisel-proxy verbs.
package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	chiselproxy "github.com/lczyk/chisel-proxy"
	"github.com/lczyk/chisel-proxy/internal/bin"
	"github.com/lczyk/chisel-proxy/pkg/deb"
	ver "github.com/lczyk/version/go"
)

const defaultName = "chisel-proxy"

// Main runs the CLI and returns a process exit code.
func Main(args []string) int {
	if len(args) == 0 {
		usage(os.Stderr)
		return 2
	}
	switch args[0] {
	case "cut", "info":
		return runChisel(args[0], args[1:])
	case "serve":
		return runServe(args[1:])
	case "version", "--version", "-v":
		fmt.Println(ver.Read(fileVersion(chiselproxy.VersionFile)))
		return 0
	case "help", "--help", "-h":
		usage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "chisel-proxy: unknown command %q\n\n", args[0])
		usage(os.Stderr)
		return 2
	}
}

type flags struct {
	port    int
	name    string
	arch    string
	version string
	release string
	key     string
	keep    bool
}

// parseArgs pulls recognised flags and positionals out of args. When forward is
// true, a "--" token ends flag/positional parsing and everything after it is
// returned as forwarded arguments.
func parseArgs(args []string, forward bool) (f flags, pos, fwd []string, err error) {
	i := 0
	for i < len(args) {
		a := args[i]
		if forward && a == "--" {
			fwd = append(fwd, args[i+1:]...)
			return f, pos, fwd, nil
		}
		if strings.HasPrefix(a, "--") {
			key := a[2:]
			val := ""
			hasVal := false
			if j := strings.IndexByte(key, '='); j >= 0 {
				val, key, hasVal = key[j+1:], key[:j], true
			}
			need := func() (string, error) {
				if hasVal {
					return val, nil
				}
				if i+1 >= len(args) {
					return "", fmt.Errorf("flag --%s needs a value", key)
				}
				i++
				return args[i], nil
			}
			switch key {
			case "port":
				v, e := need()
				if e != nil {
					return f, nil, nil, e
				}
				n, e := strconv.Atoi(v)
				if e != nil {
					return f, nil, nil, fmt.Errorf("--port: %v", e)
				}
				f.port = n
			case "name":
				if f.name, err = need(); err != nil {
					return f, nil, nil, err
				}
			case "arch":
				if f.arch, err = need(); err != nil {
					return f, nil, nil, err
				}
			case "version":
				if f.version, err = need(); err != nil {
					return f, nil, nil, err
				}
			case "release":
				if f.release, err = need(); err != nil {
					return f, nil, nil, err
				}
			case "key":
				if f.key, err = need(); err != nil {
					return f, nil, nil, err
				}
			case "keep":
				f.keep = true
			default:
				return f, nil, nil, fmt.Errorf("unknown flag --%s", key)
			}
			i++
			continue
		}
		pos = append(pos, a)
		i++
	}
	return f, pos, fwd, nil
}

// pkgNameExp is a Debian package name, as policy 5.6.1 defines it.
var pkgNameExp = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)

// splitNamedDir splits a <name>=<dir> input. A path that exists is never split,
// so a directory with '=' in its name still works as a plain input.
func splitNamedDir(p string) (name, dir string, ok bool) {
	if _, err := os.Lstat(p); err == nil {
		return "", p, false
	}
	name, dir, ok = strings.Cut(p, "=")
	if !ok || !pkgNameExp.MatchString(name) {
		return "", p, false
	}
	return name, dir, true
}

// buildInputs classifies each path by kind, following chisel's own bin- naming
// convention:
//   - a bin-*/ directory        -> packed as a bin package
//   - any other directory       -> packed as a deb package, named by a <name>=
//     prefix if it has one
//   - a .deb file               -> deb package, served as-is
//   - a .tar.xz file            -> bin package, served as-is
//   - a .yaml/.yml file         -> slice definition, spliced into the release
//     (chisel verbs only)
func buildInputs(paths []string, def deb.Defaults) (pkgs []*deb.Package, bins []*bin.Bin, slices []string, err error) {
	if len(paths) == 0 {
		return nil, nil, nil, fmt.Errorf("no inputs given")
	}
	binDef := func(name string) bin.Defaults {
		return bin.Defaults{Name: strings.TrimPrefix(name, "bin-"), Arch: def.Arch, Version: def.Version}
	}
	for _, p := range paths {
		name, p, named := splitNamedDir(p)
		fi, err := os.Stat(p)
		if err != nil {
			return nil, nil, nil, err
		}
		if named && !fi.IsDir() {
			return nil, nil, nil, fmt.Errorf("%s=%s: only a directory takes a package name", name, p)
		}
		base := filepath.Base(filepath.Clean(p))
		lower := strings.ToLower(base)
		switch {
		case fi.IsDir() && !named && strings.HasPrefix(base, "bin-"):
			b, err := bin.FromDir(p, binDef(base))
			if err != nil {
				return nil, nil, nil, err
			}
			bins = append(bins, b)
		case fi.IsDir():
			d := def
			d.Name = name
			pkg, err := deb.FromDir(p, d)
			if err != nil {
				return nil, nil, nil, err
			}
			if named && pkg.Name != name {
				return nil, nil, nil, fmt.Errorf("%s=%s: DEBIAN/control names the package %s", name, p, pkg.Name)
			}
			pkgs = append(pkgs, pkg)
		case strings.HasSuffix(lower, ".deb"):
			pkg, err := deb.FromFile(p)
			if err != nil {
				return nil, nil, nil, err
			}
			pkgs = append(pkgs, pkg)
		case strings.HasSuffix(lower, ".tar.xz"):
			b, err := bin.FromTarXZ(p, binDef(base[:len(base)-len(".tar.xz")]))
			if err != nil {
				return nil, nil, nil, err
			}
			bins = append(bins, b)
		case strings.HasSuffix(lower, ".yaml"), strings.HasSuffix(lower, ".yml"):
			slices = append(slices, p)
		case strings.HasSuffix(lower, ".tar.gz"):
			return nil, nil, nil, fmt.Errorf("%s: chisel bins are .tar.xz, not .tar.gz", p)
		default:
			return nil, nil, nil, fmt.Errorf("%s: not a .deb, .tar.xz, .yaml, or a directory", p)
		}
	}
	return pkgs, bins, slices, nil
}

// fileVersion returns the version line of a VERSION file: the first line that
// is neither blank nor a # comment.
func fileVersion(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return line
		}
	}
	return ""
}

func resolveArch(a string) (string, error) {
	if a != "" {
		if !deb.ValidArch(a) {
			return "", fmt.Errorf("invalid architecture %q", a)
		}
		return a, nil
	}
	return deb.InferArch()
}

func errf(err error) {
	fmt.Fprintf(os.Stderr, "chisel-proxy: %v\n", err)
}

func usage(w io.Writer) {
	fmt.Fprint(w, `chisel-proxy - serve your own .debs to chisel, no upload needed

usage:
  chisel-proxy cut   [flags] <deb|dir|name=dir|bin|slice.yaml>... -- <chisel cut args>
  chisel-proxy info  [flags] <deb|dir|name=dir|bin|slice.yaml>... -- <chisel info args>
  chisel-proxy serve [flags] <deb|dir|name=dir>...
  chisel-proxy version

each positional is one of:
  <deb>         a .deb file, served as-is
  <dir>         a directory, packed into a .deb (honouring DEBIAN/control if present)
  <name>=<dir>  the same, as package <name> rather than the directory's base name
  bin-<name>/   a directory, packed into a bin package (cut, info)
  <name>.tar.xz a prebuilt bin tarball, served as-is (cut, info)
  <slice.yaml>  a package slices file, spliced into the release checkout (cut, info)

a bin package is served to chisel as store package <name> over a TLS-intercepted
snap store. a slices file with a 'store:' field goes where chisel reads store
slices from (bin-slices/ in a format v3 release). works on Linux, and on macOS
with a chisel built with Go 1.27+ (SSL_CERT_FILE).

flags:
  --release <dir>   chisel-releases checkout to inject into (cut, info; default ".",
                    or, with no chisel.yaml there, a release of the proxy archive alone)
  --port <n>        proxy port (default: auto-pick a free one)
  --name <s>        suite/component/archive name (default "chisel-proxy")
  --arch <a>        Debian architecture (cut, serve; default: infer from host)
  --version <v>     packed-deb version / archive version (default "0.0.0" / from release)
  --key <file>      sign with the key in <file>, written there first if missing
  --keep            keep the temp release copy and cache dir (cut, info)

cut and info run "chisel <verb> --release <temp-copy> <your args>" with
http_proxy pointed at the proxy and a throwaway cache, then pass chisel's exit
code through. both get the identical setup, so info sees exactly what cut sees.
cut also forwards --arch to chisel when given. --release and --arch belong
before '--', never after.
serve brings the proxy up and prints the chisel.yaml blocks to paste yourself.
`)
}
