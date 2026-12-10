package apt

import (
	"io"

	"github.com/lczyk/chisel-proxy/pkg/internal/sign"
)

// Signer is the key an archive signs its InRelease with. New makes one per
// archive. A caller that builds many archives can make one Signer and pass it
// to NewWithSigner each time, which skips most of the cost of an archive.
type Signer struct {
	s *sign.Signer
}

// NewSigner generates a fresh signing key.
func NewSigner() (*Signer, error) {
	s, err := sign.New("chisel-proxy", "chisel-proxy@localhost")
	if err != nil {
		return nil, err
	}
	return &Signer{s: s}, nil
}

// ReadSigner loads a key that WritePrivateKey saved.
func ReadSigner(r io.Reader) (*Signer, error) {
	s, err := sign.Read(r)
	if err != nil {
		return nil, err
	}
	return &Signer{s: s}, nil
}

// WritePrivateKey writes the key, private half included and unencrypted, as
// an armored block. Only a release that lists the key trusts it, so it signs
// for nothing else.
func (s *Signer) WritePrivateKey(w io.Writer) error {
	return s.s.WritePrivateKey(w)
}

// KeyID returns the long key id, in the form a chisel.yaml public-key `id:`
// field takes.
func (s *Signer) KeyID() string { return s.s.KeyID() }
