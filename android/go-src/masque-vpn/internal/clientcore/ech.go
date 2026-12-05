package clientcore

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/Next1971/masque-vpn/internal/echconfig"
)

// echRejectedLog is logged once per connection attempt that has to be made
// again without ECH.
const echRejectedLog = "server rejected the ECH config; connecting without ECH"

// echConfigList decodes the profile's base64 ECHConfigList and checks that
// crypto/tls can offer it.
func echConfigList(s string) ([]byte, error) {
	enc := strings.TrimSpace(s)
	der, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		if der, err = base64.RawStdEncoding.DecodeString(enc); err != nil {
			return nil, errors.New("not base64")
		}
	}
	if err := echconfig.ValidateList(der); err != nil {
		return nil, fmt.Errorf("not an ECHConfigList: %w", err)
	}
	return der, nil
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
