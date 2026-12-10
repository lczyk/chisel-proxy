package sign

//lint:file-ignore SA1019 the test verifies with chisel's openpgp package (x/crypto) on purpose, to prove cross-compatibility

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"golang.org/x/crypto/openpgp/armor"
	"golang.org/x/crypto/openpgp/clearsign"
	"golang.org/x/crypto/openpgp/packet"
)

// decodeKeys mirrors chisel's internal/pgputil.DecodeKeys exactly, so these
// tests assert against the same logic chisel uses to accept our key material.
func decodeKeys(t *testing.T, armored []byte) (pub []*packet.PublicKey, priv []*packet.PrivateKey) {
	t.Helper()
	block, err := armor.Decode(bytes.NewReader(armored))
	assert.NoError(t, err)
	r := packet.NewReader(block.Body)
	for {
		p, err := r.Next()
		if err == io.EOF {
			break
		}
		assert.NoError(t, err)
		switch k := p.(type) {
		case *packet.PublicKey:
			pub = append(pub, k)
		case *packet.PrivateKey:
			priv = append(priv, k)
		}
	}
	return pub, priv
}

func TestArmoredPublicKeyIsSingleSignCapablePacket(t *testing.T) {
	s, err := newWithBits("t", "t@example.invalid", 1024)
	assert.NoError(t, err)
	armored, err := s.ArmoredPublicKey()
	assert.NoError(t, err)

	pub, priv := decodeKeys(t, []byte(armored))
	assert.Len(t, priv, 0)
	// chisel's DecodePubKey rejects >1 public-key packet (subkeys count too).
	assert.Len(t, pub, 1)
	assert.Equal(t, pub[0].KeyIdString(), s.KeyID())
	assert.That(t, pub[0].PubKeyAlgo.CanSign(), "primary key must be sign-capable")
}

func TestClearSignVerifiesAgainstExportedKey(t *testing.T) {
	s, err := newWithBits("t", "t@example.invalid", 1024)
	assert.NoError(t, err)
	body := []byte("Label: Ubuntu\nSuite: demo\nComponents: demo\n")
	signed, err := s.ClearSign(body)
	assert.NoError(t, err)

	// Mirror pgputil.DecodeClearSigned.
	block, _ := clearsign.Decode(signed)
	assert.NotNil(t, block, "clearsign.Decode returned nil block")
	var sigs []*packet.Signature
	r := packet.NewReader(block.ArmoredSignature.Body)
	for {
		p, err := r.Next()
		if err == io.EOF {
			break
		}
		assert.NoError(t, err)
		if sig, ok := p.(*packet.Signature); ok {
			sigs = append(sigs, sig)
		}
	}
	assert.That(t, len(sigs) > 0, "clearsigned data contains no signatures")

	// Mirror pgputil.VerifyAnySignature / VerifySignature.
	pub, _ := decodeKeys(t, []byte(mustArmor(t, s)))
	verified := false
	for _, sig := range sigs {
		h := sig.Hash.New()
		_, err := io.Copy(h, bytes.NewReader(block.Bytes))
		assert.NoError(t, err)
		if err := pub[0].VerifySignature(h, sig); err == nil {
			verified = true
			break
		}
	}
	assert.That(t, verified, "signature did not verify against the exported public key")
}

func mustArmor(t *testing.T, s *Signer) string {
	t.Helper()
	a, err := s.ArmoredPublicKey()
	assert.NoError(t, err)
	return a
}

// Key generation is most of the fixed cost of a small cut. Its time varies a
// lot from run to run, since it searches for primes, so use a high -count.
func BenchmarkNew(b *testing.B) {
	for _, bits := range []int{2048, 3072} {
		b.Run(strconv.Itoa(bits), func(b *testing.B) {
			for b.Loop() {
				if _, err := newWithBits("b", "b@example.invalid", bits); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestReadLoadsWrittenKey(t *testing.T) {
	s, err := newWithBits("t", "t@example.invalid", 1024)
	assert.NoError(t, err)
	var buf bytes.Buffer
	assert.NoError(t, s.WritePrivateKey(&buf))

	got, err := Read(&buf)
	assert.NoError(t, err)
	assert.Equal(t, got.KeyID(), s.KeyID())
	assert.Equal(t, mustArmor(t, got), mustArmor(t, s))

	// The loaded key signs, and what it signs verifies against the original's
	// public key, the check chisel makes.
	signed, err := got.ClearSign([]byte("Label: Ubuntu\n"))
	assert.NoError(t, err)
	block, _ := clearsign.Decode(signed)
	assert.NotNil(t, block, "clearsign.Decode returned nil block")
	p, err := packet.NewReader(block.ArmoredSignature.Body).Next()
	assert.NoError(t, err)
	sig, ok := p.(*packet.Signature)
	assert.That(t, ok, "no signature packet")
	h := sig.Hash.New()
	_, err = h.Write(block.Bytes)
	assert.NoError(t, err)
	pub, _ := decodeKeys(t, []byte(mustArmor(t, s)))
	assert.NoError(t, pub[0].VerifySignature(h, sig))
}

func TestReadRefuses(t *testing.T) {
	s, err := newWithBits("t", "t@example.invalid", 1024)
	assert.NoError(t, err)
	public := mustArmor(t, s)
	locked, err := newWithBits("t", "t@example.invalid", 1024)
	assert.NoError(t, err)
	assert.NoError(t, locked.entity.PrivateKey.Encrypt([]byte("pw")))
	for name, in := range map[string]string{
		"garbage":    "not a key",
		"public key": public,
		"encrypted":  mustPrivate(t, locked),
	} {
		_, err := Read(strings.NewReader(in))
		assert.That(t, err != nil, name+": want an error")
	}
}

func mustPrivate(t *testing.T, s *Signer) string {
	t.Helper()
	var buf bytes.Buffer
	assert.NoError(t, s.WritePrivateKey(&buf))
	return buf.String()
}
