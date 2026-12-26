package clientcore

import (
	"context"
	"crypto/tls"
	"errors"
	"net"

	utls "github.com/refraction-networking/utls"
)

// The TCP path's TLS handshake is made by uTLS with a ClientHello that has
// the shape of a desktop Chrome. The lists below were taken from Chrome 159
// on 5 December 2026; the extension order is shuffled per connection, as the
// browser does. crypto/tls cannot produce this: it offers three TLS 1.3
// suites, a fixed extension order, no GREASE, and another key-share group.
//
// What still differs from the browser: one extension of unidentified type
// that Chrome sent (186 bytes) is left out, there is no PSK ticket on a first
// connection, and the client certificate is asked for after the handshake.

var chromeSigAlgs = []utls.SignatureScheme{
	utls.GREASE_PLACEHOLDER,
	0x0904, // ecdsa_brainpoolP256r1tls13_sha256
	0x0905, // ecdsa_brainpoolP384r1tls13_sha384
	0x0906, // ecdsa_brainpoolP512r1tls13_sha512
	utls.ECDSAWithP256AndSHA256,
	utls.PSSWithSHA256,
	utls.PKCS1WithSHA256,
	utls.ECDSAWithP384AndSHA384,
	utls.PSSWithSHA384,
	utls.PKCS1WithSHA384,
	utls.PSSWithSHA512,
	utls.PKCS1WithSHA512,
}

var chromeCiphers = []uint16{
	utls.GREASE_PLACEHOLDER,
	utls.TLS_AES_128_GCM_SHA256,
	utls.TLS_AES_256_GCM_SHA384,
	utls.TLS_CHACHA20_POLY1305_SHA256,
	utls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	utls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
	utls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
	utls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
	utls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
	utls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
	utls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
	utls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
	utls.TLS_RSA_WITH_AES_128_GCM_SHA256,
	utls.TLS_RSA_WITH_AES_256_GCM_SHA384,
	utls.TLS_RSA_WITH_AES_128_CBC_SHA,
	utls.TLS_RSA_WITH_AES_256_CBC_SHA,
}

// chromeSpec is the ClientHello. With ECH the extension is a GREASE one
// that the library replaces with the real one for the profile's ECH config.
// Without ECH there is no such extension at all: the browser sends an empty
// one in that case, but a network that drops ECH drops that too, and this
// hello is what the connection falls back to.
func chromeSpec(alpn []string, withECH bool) *utls.ClientHelloSpec {
	exts := []utls.TLSExtension{
		&utls.UtlsGREASEExtension{},
		&utls.SNIExtension{},
		&utls.ExtendedMasterSecretExtension{},
		&utls.RenegotiationInfoExtension{Renegotiation: utls.RenegotiateOnceAsClient},
		&utls.SupportedCurvesExtension{Curves: []utls.CurveID{
			utls.GREASE_PLACEHOLDER,
			utls.X25519Kyber768Draft00,
			utls.X25519,
			utls.CurveP256,
			utls.CurveP384,
		}},
		&utls.SupportedPointsExtension{SupportedPoints: []byte{0x00}},
		&utls.SessionTicketExtension{},
		&utls.ALPNExtension{AlpnProtocols: alpn},
		&utls.StatusRequestExtension{},
		&utls.SignatureAlgorithmsExtension{SupportedSignatureAlgorithms: chromeSigAlgs},
		&utls.SCTExtension{},
		&utls.KeyShareExtension{KeyShares: []utls.KeyShare{
			{Group: utls.CurveID(utls.GREASE_PLACEHOLDER), Data: []byte{0}},
			{Group: utls.X25519Kyber768Draft00},
			{Group: utls.X25519},
		}},
		&utls.PSKKeyExchangeModesExtension{Modes: []uint8{utls.PskModeDHE}},
		&utls.SupportedVersionsExtension{Versions: []uint16{
			utls.GREASE_PLACEHOLDER,
			utls.VersionTLS13,
			utls.VersionTLS12,
		}},
		&utls.UtlsCompressCertExtension{Algorithms: []utls.CertCompressionAlgo{utls.CertCompressionBrotli}},
		&utls.ApplicationSettingsExtension{SupportedProtocols: []string{"h2"}},
	}
	if withECH {
		exts = append(exts, utls.BoringGREASEECH())
	}
	exts = append(exts, &utls.UtlsGREASEExtension{})
	return &utls.ClientHelloSpec{
		CipherSuites:       chromeCiphers,
		CompressionMethods: []byte{0x00},
		Extensions:         utls.ShuffleChromeTLSExtensions(exts),
	}
}

// uconnHandshake performs the TLS handshake with the Chrome ClientHello and
// reports whether the server accepted ECH. A rejected ECH config is reported
// as crypto/tls reports it.
func uconnHandshake(ctx context.Context, tlsConf *tls.Config, conn net.Conn) (*utls.UConn, bool, error) {
	conf := &utls.Config{
		ServerName:         tlsConf.ServerName,
		RootCAs:            tlsConf.RootCAs,
		Certificates:       utlsCertificates(tlsConf.Certificates),
		InsecureSkipVerify: tlsConf.InsecureSkipVerify,
		MinVersion:         utls.VersionTLS12,
		MaxVersion:         utls.VersionTLS13,
	}
	withECH := hasECH(tlsConf)
	if withECH {
		// uTLS offers ECH only on TLS 1.3.
		conf.MinVersion = utls.VersionTLS13
		conf.EncryptedClientHelloConfigList = tlsConf.EncryptedClientHelloConfigList
	}
	uconn := utls.UClient(conn, conf, utls.HelloCustom)
	if err := uconn.ApplyPreset(chromeSpec([]string{"h2", "http/1.1"}, withECH)); err != nil {
		return nil, false, err
	}
	if err := uconn.BuildHandshakeState(); err != nil {
		return nil, false, err
	}
	if err := uconn.HandshakeContext(ctx); err != nil {
		// The rejection has the same shape as crypto/tls reports it, so the
		// rest of the core does not need uTLS types.
		var rej *utls.ECHRejectionError
		if errors.As(err, &rej) {
			return nil, false, &tls.ECHRejectionError{RetryConfigList: rej.RetryConfigList}
		}
		return nil, false, err
	}
	return uconn, uconn.ConnectionState().ECHAccepted, nil
}

// utlsCertificates converts the client certificates: the two libraries have
// the same structure under different names.
func utlsCertificates(certs []tls.Certificate) []utls.Certificate {
	out := make([]utls.Certificate, 0, len(certs))
	for _, c := range certs {
		out = append(out, utls.Certificate{
			Certificate:                 c.Certificate,
			PrivateKey:                  c.PrivateKey,
			OCSPStaple:                  c.OCSPStaple,
			SignedCertificateTimestamps: c.SignedCertificateTimestamps,
			Leaf:                        c.Leaf,
		})
	}
	return out
}
