package main

import (
	"crypto/ecdh"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/Next1971/masque-vpn/internal/echconfig"
)

// writeECH is what -gen-ech runs: it writes echconfig.der (the list clients
// get, base64-encoded, in their profiles) and ech.key next to the server
// certificate. Existing files are kept, since a new key would make every
// issued profile's ECH config stale.
func writeECH(publicName, outDir string) error {
	key, err := echconfig.Generate(publicName)
	if err != nil {
		return err
	}
	configPath := filepath.Join(outDir, "echconfig.der")
	keyPath := filepath.Join(outDir, "ech.key")
	for _, p := range []string{configPath, keyPath} {
		if _, err := os.Stat(p); err == nil {
			return fmt.Errorf("%s already exists; not replacing the ECH key", p)
		}
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key.Private)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(configPath, key.ConfigList, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	fmt.Printf("ECH_NAME %s\n", publicName)
	fmt.Printf("ECH_CONFIG_B64 %s\n", base64.StdEncoding.EncodeToString(key.ConfigList))
	return nil
}

// loadECHKeys reads the server's ECH material. configFile holds the
// ECHConfigList the clients have (or a single ECHConfig); keyFile a PKCS#8
// X25519 private key. A config whose public key does not belong to the key
// is refused, since clients would pick it and never get through.
func loadECHKeys(configFile, keyFile string) ([]tls.EncryptedClientHelloKey, error) {
	der, err := os.ReadFile(configFile)
	if err != nil {
		return nil, fmt.Errorf("read ECH config: %w", err)
	}
	configs, err := echconfig.Split(der)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", configFile, err)
	}
	pemData, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("read ECH key: %w", err)
	}
	block, _ := pem.Decode(pemData)
	if block == nil {
		return nil, fmt.Errorf("%s: no PEM private key", keyFile)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", keyFile, err)
	}
	priv, ok := parsed.(*ecdh.PrivateKey)
	if !ok || priv.Curve() != ecdh.X25519() {
		return nil, fmt.Errorf("%s: ECH key must be X25519 (PKCS#8)", keyFile)
	}

	var keys []tls.EncryptedClientHelloKey
	for _, raw := range configs {
		config, err := echconfig.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", configFile, err)
		}
		if string(config.PublicKey) != string(priv.PublicKey().Bytes()) {
			return nil, fmt.Errorf("%s: ECH config (public name %q) does not belong to %s", configFile, config.PublicName, keyFile)
		}
		log.Printf("ECH config %02x for public name %s", config.ID, config.PublicName)
		keys = append(keys, tls.EncryptedClientHelloKey{Config: raw, PrivateKey: priv.Bytes(), SendAsRetry: true})
	}
	return keys, nil
}

// setECH enables ECH on a server tls.Config.
func setECH(tlsConf *tls.Config, keys []tls.EncryptedClientHelloKey) {
	if len(keys) == 0 {
		return
	}
	tlsConf.MinVersion = tls.VersionTLS13
	tlsConf.EncryptedClientHelloKeys = keys
}
