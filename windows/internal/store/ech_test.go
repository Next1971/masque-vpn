package store

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

// echList is a well-formed ECHConfigList for masque.test.
func echList() []byte {
	c := []byte{0x2a, 0x00, 0x20, 0x00, 0x20} // config_id, kem_id, public_key
	c = append(c, make([]byte, 32)...)
	c = append(c, 0x00, 0x04, 0x00, 0x01, 0x00, 0x01, 0x00, byte(len("masque.test"))) // cipher suite, name limit
	c = append(c, "masque.test"...)
	c = append(c, 0x00, 0x00) // extensions
	config := binary.BigEndian.AppendUint16(nil, 0xfe0d)
	config = binary.BigEndian.AppendUint16(config, uint16(len(c)))
	config = append(config, c...)
	list := binary.BigEndian.AppendUint16(nil, uint16(len(config)))
	return append(list, config...)
}

// The ECH config travels from the imported bundle into the stored profile,
// whichever layout the bundle has. Load reads the stored profile back.
func TestImportKeepsECH(t *testing.T) {
	testDataDir(t)
	ech := base64.StdEncoding.EncodeToString(echList())
	tomlBundle := strings.Replace(testBundleA, "[tls]\n", "[tls]\nech = \""+ech+"\"\n", 1)
	// The address and ECH lines in front are the ones the plain key=value
	// reader picks when the TOML layout does not decode into a profile.
	flatBundle := "address = \"vpn-a.example.com:443\"\nname = \"vpn-a.example.com\"\nech = \"" + ech + "\"\n" +
		strings.Replace(testBundleA, "[tls]\n", "", 1)
	for name, bundle := range map[string]string{"toml": tomlBundle, "flat": flatBundle} {
		if err := Import(bundle, name+".masque", "", "", ""); err != nil {
			t.Fatalf("%s: import: %v", name, err)
		}
		p, err := Load()
		if err != nil || p.ECH != ech {
			t.Fatalf("%s: loaded ECH %q (err %v), want the bundle's", name, p.ECH, err)
		}
	}

	// A value that is not an ECHConfigList is refused at import.
	bad := strings.Replace(testBundleA, "[tls]\n", "[tls]\nech = \"not an ECH config\"\n", 1)
	if err := Import(bad, "bad.masque", "", "", ""); err == nil {
		t.Fatal("import accepted a malformed ECH config")
	}
}
