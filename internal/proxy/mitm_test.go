package proxy

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/lczyk/assert"
)

// TestCertAuthorityLeafVerifies proves a minted leaf chains to the CA the way
// chisel's TLS client will verify it: the CA PEM (handed over via SSL_CERT_FILE)
// as the only root, matched by SNI hostname.
func TestCertAuthorityLeafVerifies(t *testing.T) {
	ca, err := newCertAuthority()
	assert.NoError(t, err)
	leaf, err := ca.leafFor("api.staging.snapcraft.io")
	assert.NoError(t, err)

	pool := x509.NewCertPool()
	assert.That(t, pool.AppendCertsFromPEM(ca.CertPEM()), "CA PEM did not parse")
	leafCert, err := x509.ParseCertificate(leaf.Certificate[0])
	assert.NoError(t, err)
	_, err = leafCert.Verify(x509.VerifyOptions{
		DNSName: "api.staging.snapcraft.io",
		Roots:   pool,
	})
	assert.NoError(t, err)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// proxiedClient is an HTTPS client that goes through the proxy at addr and
// trusts only roots, as the chisel child does.
func proxiedClient(addr string, roots *x509.CertPool) *http.Client {
	proxyURL, _ := url.Parse("http://" + addr)
	return &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyURL(proxyURL),
		TLSClientConfig: &tls.Config{RootCAs: roots},
	}}
}

func TestInterceptAnswersAndForwards(t *testing.T) {
	px := New(testArchive(t), nil)
	// Stands in for the real store: what the interceptor declines ends up here.
	px.direct = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		rec := httptest.NewRecorder()
		_, _ = io.WriteString(rec, "REAL:"+r.URL.String()+":"+string(body))
		return rec.Result(), nil
	})
	caPEM, err := px.EnableMITM([]string{"store.example"}, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/mine" {
			return false
		}
		body, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "FAKE:"+r.Host+":"+string(body))
		return true
	})
	assert.NoError(t, err)
	addr, stop, err := px.Start(0)
	assert.NoError(t, err)
	defer func() { _ = stop() }()

	roots := x509.NewCertPool()
	assert.That(t, roots.AppendCertsFromPEM(caPEM), "CA PEM did not parse")
	client := proxiedClient(addr, roots)

	post := func(path string) string {
		resp, err := client.Post("https://store.example"+path, "application/json", strings.NewReader("ping"))
		assert.NoError(t, err)
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	assert.Equal(t, post("/mine"), "FAKE:store.example:ping")
	assert.Equal(t, post("/other"), "REAL:https://store.example/other:ping")

	local, up := px.Counts()
	assert.Equal(t, local, int64(1))
	assert.Equal(t, up, int64(1))
}

// A host that is not intercepted is tunnelled untouched: the client sees the
// real server's own certificate.
func TestConnectTunnelsOtherHosts(t *testing.T) {
	real := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "REAL")
	}))
	defer real.Close()

	px := New(testArchive(t), nil)
	_, err := px.EnableMITM([]string{"store.example"}, func(http.ResponseWriter, *http.Request) bool { return false })
	assert.NoError(t, err)
	addr, stop, err := px.Start(0)
	assert.NoError(t, err)
	defer func() { _ = stop() }()

	roots := x509.NewCertPool()
	roots.AddCert(real.Certificate())
	resp, err := proxiedClient(addr, roots).Get(real.URL)
	assert.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, string(body), "REAL")
}

func TestConnectRefusedWithoutInterception(t *testing.T) {
	px := New(testArchive(t), nil)
	addr, stop, err := px.Start(0)
	assert.NoError(t, err)
	defer func() { _ = stop() }()

	_, err = proxiedClient(addr, nil).Get("https://store.example/")
	assert.Error(t, err, assert.AnyError)
}
