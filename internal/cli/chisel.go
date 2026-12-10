package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/lczyk/chisel-proxy/internal/bin"
	"github.com/lczyk/chisel-proxy/internal/proxy"
	"github.com/lczyk/chisel-proxy/internal/release"
	"github.com/lczyk/chisel-proxy/pkg/deb"
)

// ownedFlags are the chisel flags chisel-proxy takes before '--' and forwards
// itself, each with why chisel must not get it straight from the user.
var ownedFlags = []struct{ name, why string }{
	{"release", "it points chisel at the injected temp copy"},
	{"arch", "it also sets the architecture of the served archive"},
}

// verbFlags lists which owned flags each chisel verb accepts.
var verbFlags = map[string]map[string]bool{
	"cut":  {"release": true, "arch": true},
	"info": {"release": true},
}

// checkOwnedFlags rejects owned flags after '--', and owned flags the chisel
// verb itself would not accept.
func checkOwnedFlags(verb string, f flags, fwd []string) error {
	accepts := verbFlags[verb]
	if f.arch != "" && !accepts["arch"] {
		return fmt.Errorf("chisel %s has no --arch", verb)
	}
	for _, a := range fwd {
		for _, o := range ownedFlags {
			if a != "--"+o.name && !strings.HasPrefix(a, "--"+o.name+"=") {
				continue
			}
			if !accepts[o.name] {
				return fmt.Errorf("chisel %s has no --%s", verb, o.name)
			}
			return fmt.Errorf("--%s is chisel-proxy's own flag; put it before '--', not after (%s)", o.name, o.why)
		}
	}
	return nil
}

// runChisel runs "chisel <verb> --release <temp-copy> [--arch <a>] <forwarded
// args>" against the full setup: proxy archive, injected release copy, spliced
// slices and a throwaway cache. --arch is forwarded only when given; otherwise
// chisel picks its own default, which matches the inferred archive
// architecture. The setup never depends on verb, so every verb sees exactly
// what cut sees.
func runChisel(verb string, args []string) int {
	f, pos, fwd, err := parseArgs(args, true)
	if err != nil {
		errf(err)
		return 2
	}
	if len(fwd) == 0 {
		example := "foo_bins"
		if verb == "cut" {
			example += " --root ./rootfs"
		}
		errf(fmt.Errorf("%s needs chisel arguments after '--', e.g.:\n"+
			"  chisel-proxy %s ./foo.deb -- %s", verb, verb, example))
		return 2
	}
	if err := checkOwnedFlags(verb, f, fwd); err != nil {
		errf(err)
		return 2
	}

	name := f.name
	if name == "" {
		name = defaultName
	}
	arch, err := resolveArch(f.arch)
	if err != nil {
		errf(err)
		return 1
	}
	releaseDir := f.release
	synthetic := false
	if releaseDir == "" {
		releaseDir = "."
		_, err := os.Stat("chisel.yaml")
		synthetic = errors.Is(err, fs.ErrNotExist)
	}

	chiselBin := os.Getenv("CHISEL")
	if chiselBin == "" {
		chiselBin = "chisel"
	}

	pkgs, bins, sliceFiles, err := buildInputs(pos, deb.Defaults{Arch: arch, Version: f.version})
	if err != nil {
		errf(err)
		return 1
	}
	if len(bins) > 0 {
		// The bin path trusts our interception CA via SSL_CERT_FILE: always
		// honoured on Linux, and on macOS only by a chisel built with Go 1.27+.
		// Fail early instead of a cryptic TLS error.
		if err := checkBinPlatform(chiselBin); err != nil {
			errf(err)
			return 1
		}
	}

	archive, err := newArchive(name, arch, pkgs, f.key)
	if err != nil {
		errf(err)
		return 1
	}

	px := proxy.New(archive, log.New(os.Stderr, "[proxy] ", 0))
	var caFile string
	if len(bins) > 0 {
		store, err := bin.NewStore(bins)
		if err != nil {
			errf(err)
			return 1
		}
		caPEM, err := px.EnableMITM(store.Hosts(), store.Serve)
		if err != nil {
			errf(err)
			return 1
		}
		if caFile, err = writeCABundle(caPEM); err != nil {
			errf(err)
			return 1
		}
		if f.keep {
			fmt.Fprintf(os.Stderr, "[chisel-proxy] CA bundle: %s\n", caFile)
		} else {
			defer func() { _ = os.Remove(caFile) }()
		}
	}
	addr, stop, err := px.Start(f.port)
	if err != nil {
		errf(err)
		return 1
	}
	defer func() { _ = stop() }()

	var tmpRelease string
	var cleanupRel func() error
	if synthetic {
		fmt.Fprintf(os.Stderr, "[chisel-proxy] no chisel.yaml here and no --release, so the proxy archive is the only one\n")
		tmpRelease, cleanupRel, err = release.Synthetic(archive, f.version, sliceFiles)
	} else {
		tmpRelease, cleanupRel, err = release.Inject(releaseDir, archive, f.version, sliceFiles)
	}
	if err != nil {
		errf(err)
		return 1
	}
	if f.keep {
		fmt.Fprintf(os.Stderr, "[chisel-proxy] release copy: %s\n", tmpRelease)
	} else {
		defer func() { _ = cleanupRel() }()
	}

	// A throwaway cache so every run starts clean: no cross-run contamination.
	cacheDir, err := os.MkdirTemp("", "chisel-proxy-cache-*")
	if err != nil {
		errf(err)
		return 1
	}
	if f.keep {
		fmt.Fprintf(os.Stderr, "[chisel-proxy] cache dir: %s\n", cacheDir)
	} else {
		defer func() { _ = os.RemoveAll(cacheDir) }()
	}

	chiselArgs := []string{verb, "--release", tmpRelease}
	if f.arch != "" {
		chiselArgs = append(chiselArgs, "--arch", arch)
	}
	cmd := exec.Command(chiselBin, append(chiselArgs, fwd...)...)
	// Pass the full environment through (chisel may rely on more of it in
	// future); our entries come last so they win over any inherited copy.
	env := append(os.Environ(),
		"http_proxy=http://"+addr,
		"HTTP_PROXY=http://"+addr,
		"XDG_CACHE_HOME="+cacheDir,
	)
	if caFile != "" {
		// Bin fetches are HTTPS to the snap store: route them through us and make
		// chisel trust the interception CA.
		env = append(env,
			"https_proxy=http://"+addr,
			"HTTPS_PROXY=http://"+addr,
			"SSL_CERT_FILE="+caFile,
		)
		if runtime.GOOS == "darwin" {
			// Go 1.27+ honours SSL_CERT_FILE on darwin only behind this GODEBUG,
			// and chisel's go.mod pins the old default, so set it explicitly.
			env = append(env, "GODEBUG="+mergeGODEBUG(os.Getenv("GODEBUG"), "x509sslcertoverrideplatform=1"))
		}
	}
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	runErr := cmd.Run()
	local, upstream := px.Counts()
	fmt.Fprintf(os.Stderr, "[chisel-proxy] served locally: %d   fetched upstream: %d\n", local, upstream)

	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		errf(runErr)
		return 1
	}
	return 0
}

// writeCABundle writes the system CA bundle (so real TLS still verifies)
// followed by the proxy's ephemeral CA to a temp file, for SSL_CERT_FILE.
func writeCABundle(caPEM []byte) (string, error) {
	var buf []byte
	if sys := systemRootsPEM(); sys != nil {
		buf = append(buf, sys...)
		buf = append(buf, '\n')
	}
	buf = append(buf, caPEM...)
	f, err := os.CreateTemp("", "chisel-proxy-ca-*.pem")
	if err != nil {
		return "", err
	}
	if _, err := f.Write(buf); err != nil {
		_ = f.Close()
		return "", err
	}
	return f.Name(), f.Close()
}
