// Package sign creates an ephemeral OpenPGP key and produces the two artefacts
// chisel needs: a clearsigned InRelease and a single-packet armored public key.
// The key is generated per run unless a caller keeps one: WritePrivateKey and
// Read save it and load it back.
//
// We sign with the maintained github.com/ProtonMail/go-crypto fork. chisel
// verifies with the frozen golang.org/x/crypto/openpgp; the OpenPGP wire format
// is identical, so its output verifies there. To stay within what the frozen
// verifier can parse, the key is forced to RSA and version 4. Only a temp
// release copy made for the same run ever trusts the key, so its size buys no
// security, and 2048 bits keeps key generation a fraction of the cost of 3072.
package sign

import (
	"bytes"
	"crypto"
	"fmt"
	"io"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// Signer holds one ephemeral signing key.
type Signer struct {
	entity *openpgp.Entity
	cfg    *packet.Config
}

// New generates a fresh signing key. name and email are cosmetic; chisel checks
// neither.
func New(name, email string) (*Signer, error) {
	return newWithBits(name, email, 2048)
}

func newConfig(bits int) *packet.Config {
	return &packet.Config{
		Algorithm:   packet.PubKeyAlgoRSA, // RSA v4 keeps the frozen x/crypto verifier able to parse it
		RSABits:     bits,
		DefaultHash: crypto.SHA256,
		V6Keys:      false,
	}
}

func newWithBits(name, email string, bits int) (*Signer, error) {
	cfg := newConfig(bits)
	e, err := openpgp.NewEntity(name, "chisel-proxy ephemeral archive key", email, cfg)
	if err != nil {
		return nil, fmt.Errorf("cannot generate signing key: %w", err)
	}
	// Drop the encryption subkey: it serialises as a second public-key packet,
	// and chisel rejects armor holding more than one. Leaves the sign-capable
	// primary alone.
	e.Subkeys = nil
	return &Signer{entity: e, cfg: cfg}, nil
}

// Read loads a key that WritePrivateKey saved. It refuses anything but one
// unencrypted RSA v4 key with no subkeys, the only form chisel can verify.
func Read(r io.Reader) (*Signer, error) {
	el, err := openpgp.ReadArmoredKeyRing(r)
	if err != nil {
		return nil, fmt.Errorf("cannot read signing key: %w", err)
	}
	if len(el) != 1 {
		return nil, fmt.Errorf("cannot read signing key: want one key, found %d", len(el))
	}
	e := el[0]
	switch {
	case e.PrivateKey == nil:
		return nil, fmt.Errorf("cannot read signing key: no private key")
	case e.PrivateKey.Encrypted:
		return nil, fmt.Errorf("cannot read signing key: private key is encrypted")
	case e.PrimaryKey.PubKeyAlgo != packet.PubKeyAlgoRSA || e.PrimaryKey.Version != 4:
		return nil, fmt.Errorf("cannot read signing key: not an RSA v4 key")
	case len(e.Subkeys) > 0:
		return nil, fmt.Errorf("cannot read signing key: has subkeys")
	}
	return &Signer{entity: e, cfg: newConfig(0)}, nil
}

// WritePrivateKey writes the key, private half included and unencrypted, as an
// armored block that Read loads.
func (s *Signer) WritePrivateKey(w io.Writer) error {
	aw, err := armor.Encode(w, openpgp.PrivateKeyType, nil)
	if err != nil {
		return err
	}
	if err := s.entity.SerializePrivateWithoutSigning(aw, s.cfg); err != nil {
		return err
	}
	return aw.Close()
}

// KeyID returns the 16-hex-uppercase long key id, the form chisel matches a
// chisel.yaml public-key `id:` against (packet.PublicKey.KeyIdString).
func (s *Signer) KeyID() string {
	return s.entity.PrimaryKey.KeyIdString()
}

// ArmoredPublicKey returns the primary public key as an armored block.
func (s *Signer) ArmoredPublicKey() (string, error) {
	var buf bytes.Buffer
	w, err := armor.Encode(&buf, openpgp.PublicKeyType, nil)
	if err != nil {
		return "", err
	}
	if err := s.entity.Serialize(w); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// ClearSign wraps body in an OpenPGP clearsigned message, the InRelease form
// chisel decodes with pgputil.DecodeClearSigned.
func (s *Signer) ClearSign(body []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := clearsign.Encode(&buf, s.entity.PrivateKey, s.cfg)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(body); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}
