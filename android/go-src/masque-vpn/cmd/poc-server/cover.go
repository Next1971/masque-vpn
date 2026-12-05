package main

import (
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
)

// coverPage is what the TCP side returns to a browser, a probe, or a client
// certificate that is not allowed to open a tunnel, when no cover_proxy is
// configured.
const coverPage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Notes</title>
</head>
<body>
<h1>Notes</h1>
<p>A few lines about the weather and the street outside.</p>
</body>
</html>
`

func serveCover(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(coverPage))
}

// newCoverProxy forwards every non-tunnel request to origin, an http:// or
// https:// URL such as a web server on 127.0.0.1. The VPN's address then
// shows that site instead of coverPage. The visitor's Host header is passed
// on unchanged, so the origin serves the same site it would have served
// without the VPN in front of it.
func newCoverProxy(origin string) (http.Handler, error) {
	u, err := parseCoverOrigin(origin)
	if err != nil {
		return nil, err
	}
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			pr.SetXForwarded()
			pr.Out.Host = pr.In.Host
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("cover site: %v", err)
			http.Error(w, "Bad Gateway", http.StatusBadGateway)
		},
	}, nil
}

func parseCoverOrigin(origin string) (*url.URL, error) {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("cover_proxy %q must be an http:// or https:// URL", origin)
	}
	return u, nil
}
