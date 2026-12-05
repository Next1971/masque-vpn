package echconfig

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func TestGenerateRoundTrip(t *testing.T) {
	key, err := Generate("vpn.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(key.ConfigList) != len(key.Config)+2 {
		t.Fatalf("list %d bytes, config %d", len(key.ConfigList), len(key.Config))
	}
	configs, err := Split(key.ConfigList)
	if err != nil || len(configs) != 1 || !bytes.Equal(configs[0], key.Config) {
		t.Fatalf("split list: %v %x", err, configs)
	}
	if configs, err := Split(key.Config); err != nil || len(configs) != 1 {
		t.Fatalf("split single config: %v %x", err, configs)
	}
	c, err := Parse(key.Config)
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicName != "vpn.example.com" || c.KEM != kemX25519 || !bytes.Equal(c.PublicKey, key.Private.PublicKey().Bytes()) {
		t.Fatalf("parsed %+v", c)
	}
	if err := ValidateList(key.ConfigList); err != nil {
		t.Fatal(err)
	}

	// Every key has its own config, and a list may carry several.
	other, err := Generate("vpn.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(other.Config, key.Config) {
		t.Fatal("two keys produced the same config")
	}
	list := binary.BigEndian.AppendUint16(nil, uint16(len(key.Config)+len(other.Config)))
	list = append(append(list, key.Config...), other.Config...)
	if configs, err := Split(list); err != nil || len(configs) != 2 {
		t.Fatalf("split two configs: %v %x", err, configs)
	}
}

func TestValidateListRejectsGarbage(t *testing.T) {
	key, _ := Generate("vpn.example.com")
	for name, der := range map[string][]byte{
		"empty":       nil,
		"short":       {0x00},
		"bad length":  {0x00, 0x10},
		"truncated":   key.ConfigList[:len(key.ConfigList)-1],
		"not a list":  []byte("AEX+DQBTaW5zaQ=="),
		"no config":   {0x00, 0x00},
		"config only": key.Config[:len(key.Config)-1],
	} {
		if err := ValidateList(der); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestGenerateRejectsUnusableNames(t *testing.T) {
	// crypto/tls skips configs whose public name is not a DNS name with a
	// dot, and RFC 9849 forbids an IP address.
	for _, name := range []string{"", "localhost", "198.51.100.7", "-bad.example.com", "bad..example.com", "example.com.", "bad_label.example.com", "exa mple.com", strings.Repeat("a.", 127) + "com"} {
		if _, err := Generate(name); err == nil {
			t.Errorf("public name %q was accepted", name)
		}
	}
	if _, err := Generate("m1.example.com"); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateRefusesSomeoneElsesPublicName(t *testing.T) {
	// The public name has to be a name this server answers for.
	for _, name := range []string{"cloudflare-ech.com", "Cloudflare-ECH.com"} {
		if _, err := Generate(name); err == nil {
			t.Errorf("public name %q was accepted", name)
		}
	}
}
