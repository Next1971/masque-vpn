package main

import (
	"crypto/tls"
	"crypto/x509"
)

// serverTLS is the TLS configuration behind both listeners, before HTTP/3
// and HTTP/2 adjust the ALPN. caPool signs the client certificates; a nil
// pool disables client authentication. echKeys is optional.
//
// The pool deliberately stays out of tls.Config.ClientCAs. Go would copy its
// subject names into CertificateRequest, naming the CA that issued the
// client certificates to every peer of the server. The certificate is
// verified against the pool in verifyClient instead.
func serverTLS(certs *certReloader, caPool *x509.CertPool, echKeys []tls.EncryptedClientHelloKey) *tls.Config {
	tlsConf := &tls.Config{GetCertificate: certs.GetCertificate}
	setECH(tlsConf, echKeys)
	if caPool != nil {
		// UDP authenticates here, at the TLS layer: nothing later stops a
		// peer without a certificate from asking for a tunnel.
		tlsConf.ClientAuth = tls.RequestClientCert
		tlsConf.VerifyConnection = verifyClient(caPool)
	}
	return tlsConf
}

// tcpTLSConfig is the TCP side of serverTLS. The certificate is still
// requested, but the decision is left to the HTTP handler, so a browser or a
// probe without one can be answered with the site.
func tcpTLSConfig(tlsConf *tls.Config) *tls.Config {
	tcp := tlsConf.Clone()
	if tlsConf.ClientAuth != tls.NoClientCert {
		tcp.ClientAuth = tls.RequestClientCert
		tcp.VerifyConnection = nil
	}
	return tcp
}

// verifyClient is tls.Config.VerifyConnection for one trusted pool.
func verifyClient(roots *x509.CertPool) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		if _, err := verifyChain(cs.PeerCertificates, roots); err != nil {
			return &tls.CertificateVerificationError{UnverifiedCertificates: cs.PeerCertificates, Err: err}
		}
		return nil
	}
}
