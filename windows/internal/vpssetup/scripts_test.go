package vpssetup

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// The wizard embeds its own copies of the server scripts. They have to stay
// the same files, so a server installed from the wizard behaves like one
// installed from server/install.sh.
func TestEmbeddedScriptsMatchServer(t *testing.T) {
	for _, pair := range [][2]string{
		{"assets/install.sh", "../../../server/install.sh"},
		{"assets/gen-config.sh", "../../../server/scripts/gen-config.sh"},
	} {
		a, err := os.ReadFile(pair[0])
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(pair[1])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs from %s", pair[0], pair[1])
		}
	}
}

// An install gives its CA a name of its own, makes an ECH key, and can use a
// public certificate; profiles issued later carry the same ECH config.
func TestScriptsNameCAAndCarryECH(t *testing.T) {
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for path, want := range map[string][]string{
		"assets/install.sh":      {"--ca-name", "--ech-bin", "MASQUE_ECH_NAME", "MASQUE_SERVER_CERT", "MASQUE_CLIENT_ROOT", "ECH_OK"},
		"assets/gen-config.sh":   {"--server-cert", "--client-root", "--ech-config", "--no-ech", "--cover-proxy", "ech_config =", "ech_key"},
		"assets/issue-client.sh": {"--ech-config"},
	} {
		text := read(path)
		for _, s := range want {
			if !strings.Contains(text, s) {
				t.Errorf("%s missing %q", path, s)
			}
		}
	}
}
