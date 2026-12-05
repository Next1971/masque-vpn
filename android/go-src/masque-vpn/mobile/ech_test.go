package mobile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProfileFromConfigECH(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ech.txt")
	if err := os.WriteFile(path, []byte("AEX+DQBVaW5zaW5zaW5zaQ==\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := profileFromConfig(&Config{ECHPath: path})
	if p.ECH != "AEX+DQBVaW5zaW5zaW5zaQ==" {
		t.Fatalf("ECH %q", p.ECH)
	}
	if p := profileFromConfig(&Config{ECHPath: path + ".missing"}); p.ECH != "" {
		t.Fatalf("missing file gave ECH %q", p.ECH)
	}
	if p := profileFromConfig(&Config{}); p.ECH != "" {
		t.Fatalf("no path gave ECH %q", p.ECH)
	}
}
