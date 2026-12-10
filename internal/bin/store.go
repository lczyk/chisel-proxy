package bin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// The hosts chisel's bin store client talks to: production by default, staging
// when CHISEL_BIN_STAGING is set. The client only downloads from the host it
// resolved on, so the artifact is served from whichever host was asked.
const (
	APIHost        = "api.snapcraft.io"
	StagingAPIHost = "api.staging.snapcraft.io"

	resolvePath    = "/v2/revisions/resolve"
	downloadPrefix = "/chisel-proxy/bins/"

	maxResolveBody = 1 << 20
)

// Store is a fake snap-store bins endpoint serving the given bins.
type Store struct {
	bins map[string]*Bin // realname -> bin
}

// NewStore indexes bins by their realname.
func NewStore(bins []*Bin) (*Store, error) {
	m := make(map[string]*Bin, len(bins))
	for _, b := range bins {
		if _, ok := m[b.Name]; ok {
			return nil, fmt.Errorf("bin %q given more than once", b.Name)
		}
		m[b.Name] = b
	}
	return &Store{bins: m}, nil
}

// Hosts are the TLS hosts the proxy must intercept for this store.
func (s *Store) Hosts() []string { return []string{APIHost, StagingAPIHost} }

// Serve answers a resolve or download request for one of the store's bins and
// reports whether it did. A request for anything else is left untouched, body
// included, so the caller can send it on to the real store.
func (s *Store) Serve(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == resolvePath:
		return s.serveResolve(w, r)
	case strings.HasPrefix(r.URL.Path, downloadPrefix):
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, downloadPrefix), ".tar.xz")
		b, ok := s.bins[name]
		if !ok {
			return false
		}
		w.Header().Set("Content-Type", "application/x-xz")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(b.TarXZ)))
		_, _ = w.Write(b.TarXZ)
		return true
	}
	return false
}

// The JSON shapes below mirror the store's revisions/resolve endpoint, as far
// as chisel reads it.
type resolveRequest struct {
	Packages []struct {
		InstanceKey string `json:"instance-key"`
		Name        string `json:"name"`
	} `json:"packages"`
}

type resolveResponse struct {
	PackageResults []resolveResult `json:"package-results"`
}

type resolveResult struct {
	InstanceKey string `json:"instance-key"`
	Status      string `json:"status"`
	Result      struct {
		Revision struct {
			Version  string `json:"version"`
			Revision int    `json:"revision"`
			Download struct {
				URL     string `json:"url"`
				SHA3384 string `json:"sha3-384"`
				Size    int    `json:"size"`
			} `json:"download"`
		} `json:"revision"`
	} `json:"result"`
}

// serveResolve answers a resolve request whose packages are all ours, whatever
// channel, os or architecture it asks for: an injected bin stands in for every
// revision of its name. chisel resolves one package per request, so a request
// naming any other package is left whole for the real store.
func (s *Store) serveResolve(w http.ResponseWriter, r *http.Request) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxResolveBody))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return false
	}
	var req resolveRequest
	if err := json.Unmarshal(body, &req); err != nil || len(req.Packages) == 0 {
		return false
	}
	var resp resolveResponse
	for _, p := range req.Packages {
		b, ok := s.bins[p.Name]
		if !ok {
			return false
		}
		res := resolveResult{InstanceKey: p.InstanceKey, Status: "ok"}
		res.Result.Revision.Version = b.Version
		res.Result.Revision.Revision = 1
		res.Result.Revision.Download.URL = "https://" + r.Host + downloadPrefix + b.Name + ".tar.xz"
		res.Result.Revision.Download.SHA3384 = b.SHA3384
		res.Result.Revision.Download.Size = b.Size
		resp.PackageResults = append(resp.PackageResults, res)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
	return true
}
