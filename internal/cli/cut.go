package cli

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/lczyk/chisel-proxy/internal/apt"
	"github.com/lczyk/chisel-proxy/internal/bin"
	"github.com/lczyk/chisel-proxy/internal/deb"
	"github.com/lczyk/chisel-proxy/internal/proxy"
	"github.com/lczyk/chisel-proxy/internal/release"
	"github.com/lczyk/chisel-proxy/internal/sign"
)

func runCut(args []string) int {
	f, pos, fwd, err := parseArgs(args, true)
	if err != nil {
		errf(err)
		return 2
	}
	if len(fwd) == 0 {
		errf(fmt.Errorf("cut needs chisel arguments after '--', e.g.:\n" +
			"  chisel-proxy cut ./foo.deb -- foo_bins --root ./rootfs"))
		return 2
	}
	for _, a := range fwd {
		if a == "--release" || strings.HasPrefix(a, "--release=") {
			errf(fmt.Errorf("--release is chisel-proxy's own flag; put it before '--', not after (it points chisel at the injected temp copy)"))
			return 2
		}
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
	if releaseDir == "" {
		releaseDir = "."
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

	signer, err := sign.New("chisel-proxy", "chisel-proxy@localhost")
	if err != nil {
		errf(err)
		return 1
	}
	archive, err := apt.New(name, arch, pkgs, signer)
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

	tmpRelease, cleanupRel, err := release.Inject(releaseDir, archive, signer, f.version, sliceFiles)
	if err != nil {
		errf(err)
		return 1
	}
	if f.keep {
		fmt.Fprintf(os.Stderr, "[chisel-proxy] release copy: %s\n", tmpRelease)
	} else {
		defer func() { _ = cleanupRel() }()
	}

	// A throwaway cache so every cut starts clean: no cross-run contamination.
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

	cmd := exec.Command(chiselBin, append([]string{"cut", "--release", tmpRelease}, fwd...)...)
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
