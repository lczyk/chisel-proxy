package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lczyk/chisel-proxy/pkg/apt"
	"github.com/lczyk/chisel-proxy/pkg/deb"
)

// newArchive builds the archive, signed with the key in keyPath if one is
// given, or with a fresh key of its own.
func newArchive(name, arch string, pkgs []*deb.Package, keyPath string) (*apt.Archive, error) {
	if keyPath == "" {
		return apt.New(name, arch, pkgs)
	}
	s, err := keySigner(keyPath)
	if err != nil {
		return nil, err
	}
	return apt.NewWithSigner(name, arch, pkgs, s)
}

// keySigner reads the key at path, or makes one and writes it there if the file
// is missing. A file that does not parse is an error, never overwritten.
func keySigner(path string) (*apt.Signer, error) {
	s, err := readKey(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}

	s, err = apt.NewSigner()
	if err != nil {
		return nil, err
	}
	// Written whole under a temp name and then linked into place, so a run
	// never reads a half-written key, and of two runs racing to create it the
	// one that loses reads the winner's.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".chisel-proxy-key-*")
	if err != nil {
		return nil, fmt.Errorf("--key: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := s.WritePrivateKey(tmp); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("--key: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("--key: %w", err)
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return readKey(path)
		}
		return nil, fmt.Errorf("--key: %w", err)
	}
	return s, nil
}

func readKey(path string) (*apt.Signer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("--key: %w", err)
	}
	defer f.Close()
	s, err := apt.ReadSigner(f)
	if err != nil {
		return nil, fmt.Errorf("--key %s: %w", path, err)
	}
	return s, nil
}
