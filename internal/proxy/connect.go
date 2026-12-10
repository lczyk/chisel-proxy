package proxy

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

// Interceptor answers a request to an intercepted host and reports whether it
// did. A request it does not answer must be left untouched, body included: the
// proxy then sends it on to the real host.
type Interceptor func(w http.ResponseWriter, r *http.Request) bool

// mitm is the TLS interception state: a loopback HTTPS server that holds the
// forged certificates, and the hosts whose CONNECTs are tunnelled to it rather
// than to the real host.
type mitm struct {
	ca        *certAuthority
	hosts     map[string]bool
	intercept Interceptor
	addr      string
}

// startMITM serves the interception handler over TLS on a loopback port.
func (p *Proxy) startMITM() (stop func() error, err error) {
	ln, err := tls.Listen("tcp", "127.0.0.1:0", p.mitm.ca.tlsConfig())
	if err != nil {
		return nil, err
	}
	p.mitm.addr = ln.Addr().String()
	forward := &httputil.ReverseProxy{
		Transport: p.direct,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(&url.URL{Scheme: "https", Host: pr.In.Host})
			pr.Out.Host = pr.In.Host
		},
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.mitm.intercept(w, r) {
			p.local.Add(1)
			p.logf("local    https://%s%s", r.Host, r.URL.Path)
			return
		}
		p.upstream.Add(1)
		p.logf("upstream https://%s%s", r.Host, r.URL.Path)
		forward.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	return srv.Close, nil
}

// handleConnect serves an HTTP CONNECT, which only reaches us when the child was
// given https_proxy for TLS interception. An intercepted host is tunnelled to
// the loopback HTTPS server, any other to the real host.
func (p *Proxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	if p.mitm == nil {
		http.Error(w, "CONNECT not supported", http.StatusMethodNotAllowed)
		return
	}
	target := r.Host
	hostname := target
	if h, _, err := net.SplitHostPort(target); err == nil {
		hostname = h
	}
	intercepted := p.mitm.hosts[hostname]
	if intercepted {
		target = p.mitm.addr
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "proxy: connection hijacking unsupported", http.StatusInternalServerError)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	server, err := net.DialTimeout("tcp", target, 20*time.Second)
	if err != nil {
		p.logf("tunnel error %s: %v", r.Host, err)
		_, _ = client.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	defer server.Close()
	if _, err := client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
		return
	}
	if !intercepted {
		p.upstream.Add(1)
		p.logf("tunnel   %s", r.Host)
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(server, client); done <- struct{}{} }()
	go func() { _, _ = io.Copy(client, server); done <- struct{}{} }()
	<-done
}
