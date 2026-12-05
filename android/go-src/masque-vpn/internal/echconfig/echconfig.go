// Package echconfig builds and parses Encrypted Client Hello material
// (RFC 9849). A server keeps an ECHConfig and the matching HPKE key; the
// clients receive the same config wrapped in an ECHConfigList, which is the
// form crypto/tls wants on each side.
package echconfig

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"golang.org/x/crypto/hkdf"
)

const (
	version    = 0xfe0d
	kemX25519  = 0x0020 // DHKEM(X25519, HKDF-SHA256)
	kdfSHA256  = 0x0001
	aeadAES128 = 0x0001 // AES-128-GCM
)

var (
	ErrMalformed = errors.New("malformed ECHConfig")
	ErrNone      = errors.New("ECHConfigList holds no usable config")
)

// Key is one generated ECH key pair with its config in both wire forms.
type Key struct {
	Config     []byte // one marshalled ECHConfig: tls.EncryptedClientHelloKey.Config
	ConfigList []byte // the same config in an ECHConfigList: tls.Config.EncryptedClientHelloConfigList
	Private    *ecdh.PrivateKey
}

// Generate creates an X25519 key pair and an ECHConfig naming publicName.
// publicName is the server name an observer of the ClientHello sees; it has
// to be a DNS name covered by the server certificate, and it has to be this
// server's own. Cloudflare's public name on another server marks the
// handshake as unusual instead of hiding anything.
func Generate(publicName string) (*Key, error) {
	if err := validPublicName(publicName); err != nil {
		return nil, err
	}
	if strings.EqualFold(publicName, "cloudflare-ech.com") {
		return nil, fmt.Errorf("ECH public name %q is Cloudflare's own; use a name this server answers for", publicName)
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pub := priv.PublicKey().Bytes()

	id, err := configID(pub)
	if err != nil {
		return nil, err
	}

	var contents []byte
	contents = append(contents, id)                               // config_id
	contents = binary.BigEndian.AppendUint16(contents, kemX25519) // kem_id
	contents = binary.BigEndian.AppendUint16(contents, uint16(len(pub)))
	contents = append(contents, pub...)
	suites := binary.BigEndian.AppendUint16(nil, kdfSHA256)
	suites = binary.BigEndian.AppendUint16(suites, aeadAES128)
	contents = binary.BigEndian.AppendUint16(contents, uint16(len(suites)))
	contents = append(contents, suites...)
	contents = append(contents, 0) // maximum_name_length: no limit
	contents = append(contents, byte(len(publicName)))
	contents = append(contents, publicName...)
	contents = binary.BigEndian.AppendUint16(contents, 0) // extensions

	config := binary.BigEndian.AppendUint16(nil, version)
	config = binary.BigEndian.AppendUint16(config, uint16(len(contents)))
	config = append(config, contents...)

	list := binary.BigEndian.AppendUint16(nil, uint16(len(config)))
	list = append(list, config...)
	return &Key{Config: config, ConfigList: list, Private: priv}, nil
}

// configID derives the identifier from the public key with HKDF, so every
// key gets its own id and a config rebuilt from the same key is identical.
func configID(pub []byte) (byte, error) {
	label := "tls13 ech config_id"
	context := binary.BigEndian.AppendUint16(nil, kemX25519)
	context = binary.BigEndian.AppendUint16(context, uint16(len(pub)))
	info := binary.BigEndian.AppendUint16(nil, 1)
	info = append(info, byte(len(label)))
	info = append(info, label...)
	info = append(info, byte(len(context)))
	info = append(info, context...)
	out := make([]byte, 1)
	if _, err := io.ReadFull(hkdf.Expand(sha256.New, pub, info), out); err != nil {
		return 0, err
	}
	return out[0], nil
}

// Split returns the ECHConfigs in der, which is either one ECHConfig or an
// ECHConfigList. Both are accepted so the server can read the same file that
// is handed out to clients.
func Split(der []byte) ([][]byte, error) {
	if len(der) >= 2 && binary.BigEndian.Uint16(der) == version {
		return [][]byte{der}, nil
	}
	if len(der) < 2 {
		return nil, ErrMalformed
	}
	if int(binary.BigEndian.Uint16(der)) != len(der)-2 {
		return nil, fmt.Errorf("%w: list length %d does not match %d bytes", ErrMalformed, binary.BigEndian.Uint16(der), len(der)-2)
	}
	var configs [][]byte
	for rest := der[2:]; len(rest) > 0; {
		if len(rest) < 4 {
			return nil, ErrMalformed
		}
		n := 4 + int(binary.BigEndian.Uint16(rest[2:]))
		if n > len(rest) {
			return nil, ErrMalformed
		}
		configs = append(configs, rest[:n])
		rest = rest[n:]
	}
	if len(configs) == 0 {
		return nil, ErrNone
	}
	return configs, nil
}

// ValidateList checks that der is an ECHConfigList crypto/tls can use.
func ValidateList(der []byte) error {
	configs, err := Split(der)
	if err != nil {
		return err
	}
	for _, c := range configs {
		if _, err := parse(c); err != nil {
			return err
		}
	}
	return nil
}

// Config is the parsed head of an ECHConfig.
type Config struct {
	ID         uint8
	KEM        uint16
	PublicKey  []byte
	PublicName string
}

// Parse reads the fields of one ECHConfig.
func Parse(config []byte) (Config, error) { return parse(config) }

// PublicName returns the name an ECHConfig shows to the network.
func PublicName(config []byte) (string, error) {
	c, err := parse(config)
	if err != nil {
		return "", err
	}
	return c.PublicName, nil
}

func parse(config []byte) (Config, error) {
	var c Config
	if len(config) < 4 || binary.BigEndian.Uint16(config) != version {
		return c, fmt.Errorf("%w: not an ECHConfig", ErrMalformed)
	}
	if int(binary.BigEndian.Uint16(config[2:])) != len(config)-4 {
		return c, fmt.Errorf("%w: length %d does not match %d bytes", ErrMalformed, binary.BigEndian.Uint16(config[2:]), len(config)-4)
	}
	s := config[4:]
	u8 := func() (byte, bool) {
		if len(s) < 1 {
			return 0, false
		}
		v := s[0]
		s = s[1:]
		return v, true
	}
	u16 := func() (uint16, bool) {
		if len(s) < 2 {
			return 0, false
		}
		v := binary.BigEndian.Uint16(s)
		s = s[2:]
		return v, true
	}
	bytes := func(n int) ([]byte, bool) {
		if n > len(s) {
			return nil, false
		}
		v := s[:n]
		s = s[n:]
		return v, true
	}
	var ok bool
	if c.ID, ok = u8(); !ok {
		return c, ErrMalformed
	}
	if c.KEM, ok = u16(); !ok {
		return c, ErrMalformed
	}
	var n uint16
	if n, ok = u16(); !ok {
		return c, ErrMalformed
	}
	if c.PublicKey, ok = bytes(int(n)); !ok {
		return c, ErrMalformed
	}
	if n, ok = u16(); !ok { // cipher_suites
		return c, ErrMalformed
	}
	if _, ok = bytes(int(n)); !ok {
		return c, ErrMalformed
	}
	if _, ok = u8(); !ok { // maximum_name_length
		return c, ErrMalformed
	}
	var l byte
	if l, ok = u8(); !ok {
		return c, ErrMalformed
	}
	name, ok := bytes(int(l))
	if !ok || len(s) < 2 {
		return c, ErrMalformed
	}
	c.PublicName = string(name)
	return c, nil
}

// validPublicName mirrors what crypto/tls requires of public_name before it
// offers a config: a DNS name with at least two labels. An IP address is
// excluded as well, as RFC 9849 does.
func validPublicName(name string) error {
	if name == "" || len(name) > 253 {
		return fmt.Errorf("ECH public name %q must be 1 to 253 characters", name)
	}
	if net.ParseIP(name) != nil {
		return fmt.Errorf("ECH public name %q must be a domain name, not an IP address", name)
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return fmt.Errorf("ECH public name %q must be a domain name with at least two labels", name)
	}
	for _, label := range labels {
		n := len(label)
		if n == 0 || n > 63 || label[0] == '-' || label[n-1] == '-' {
			return fmt.Errorf("ECH public name %q is not a valid domain name", name)
		}
		for i := 0; i < n; i++ {
			if c := label[i]; !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return fmt.Errorf("ECH public name %q is not a valid domain name", name)
			}
		}
	}
	return nil
}
