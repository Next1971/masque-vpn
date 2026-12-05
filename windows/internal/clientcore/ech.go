package clientcore

import (
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
)

// echRejectedLog is logged once per connection attempt that has to be made
// again without ECH.
const echRejectedLog = "server rejected the ECH config; connecting without ECH"

// echConfigList decodes the profile's base64 ECHConfigList and checks that
// it has the shape crypto/tls accepts.
func echConfigList(s string) ([]byte, error) {
	enc := strings.TrimSpace(s)
	der, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		if der, err = base64.RawStdEncoding.DecodeString(enc); err != nil {
			return nil, errors.New("not base64")
		}
	}
	if !validECHConfigList(der) {
		return nil, errors.New("not an ECHConfigList")
	}
	return der, nil
}

// validECHConfigList checks a two-byte length that covers everything after
// it and at least one ECHConfig of the version crypto/tls implements.
func validECHConfigList(der []byte) bool {
	if len(der) < 6 || int(binary.BigEndian.Uint16(der)) != len(der)-2 {
		return false
	}
	for rest := der[2:]; len(rest) > 0; {
		if len(rest) < 4 || binary.BigEndian.Uint16(rest) != 0xfe0d {
			return false
		}
		n := 4 + int(binary.BigEndian.Uint16(rest[2:]))
		if n > len(rest) {
			return false
		}
		rest = rest[n:]
	}
	return true
}

// echRejected reports whether a handshake failed because the server did not
// accept the profile's ECH config: a server without ECH, or one whose key
// was rotated. The rejected handshake was bound to the public name, so the
// connection is made again without ECH instead of being reused.
func echRejected(err error) bool {
	var rej *tls.ECHRejectionError
	return errors.As(err, &rej)
}

// withoutECH is the TLS configuration of that retry.
func withoutECH(tlsConf *tls.Config) *tls.Config {
	plain := tlsConf.Clone()
	plain.EncryptedClientHelloConfigList = nil
	return plain
}

func hasECH(tlsConf *tls.Config) bool {
	return tlsConf != nil && len(tlsConf.EncryptedClientHelloConfigList) > 0
}
