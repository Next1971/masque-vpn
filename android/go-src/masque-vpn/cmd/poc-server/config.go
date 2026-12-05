// config.go reads server configuration from TOML (E1).
// Flags remain overrides/fallbacks: if -config is not set, flags are used.
package main

import (
	"fmt"

	"github.com/BurntSushi/toml"
)

// Config is the server config.toml structure.
type Config struct {
	Server  ServerSection  `toml:"server"`
	TLS     TLSSection     `toml:"tls"`
	TUN     TUNSection     `toml:"tun"`
	Network NetworkSection `toml:"network"`
}

type ServerSection struct {
	Bind       string `toml:"bind"`
	ServerName string `toml:"server_name"`
}

type TLSSection struct {
	Cert       string   `toml:"cert"`
	Key        string   `toml:"key"`
	ClientCA   string   `toml:"client_ca"`   // empty = no mTLS
	BlockedCNs []string `toml:"blocked_cns"` // optional extra CNs; also /opt/masque/blocked_cns

	// ECHConfig and ECHKey enable Encrypted Client Hello. ECHConfig is the
	// ECHConfigList the client profiles carry (echconfig.der from
	// "vpn-server -gen-ech"); ECHKey is its PKCS#8 X25519 key.
	ECHConfig string `toml:"ech_config"`
	ECHKey    string `toml:"ech_key"`

	// CoverProxy is an http:// or https:// origin (such as a local web
	// server) that answers every request which is not a VPN session.
	CoverProxy string `toml:"cover_proxy"`
}

type TUNSection struct {
	Name string `toml:"name"`
	MTU  int    `toml:"mtu"`
}

type NetworkSection struct {
	TunAddr    string `toml:"tun_addr"`     // server tunnel address, e.g. 10.8.0.1/24
	PoolCIDR   string `toml:"pool_cidr"`    // client assignment pool, e.g. 10.8.0.0/24
	Route      string `toml:"route"`        // route advertised to the client, e.g. 0.0.0.0/0
	TunAddrV6  string `toml:"tun_addr_v6"`  // optional IPv6 TUN address, e.g. fd00:8::1/64
	PoolCIDRV6 string `toml:"pool_cidr_v6"` // optional IPv6 client pool, e.g. fd00:8::/64
	RouteV6    string `toml:"route_v6"`     // optional IPv6 route, default ::/0 when pool is set
}

// LoadConfig reads and validates config.toml.
func LoadConfig(path string) (*Config, error) {
	var c Config
	md, err := toml.DecodeFile(path, &c)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if undec := md.Undecoded(); len(undec) > 0 {
		return nil, fmt.Errorf("unknown keys in config: %v", undec)
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) validate() error {
	if c.Server.Bind == "" {
		return fmt.Errorf("server.bind is required")
	}
	if c.Server.ServerName == "" {
		return fmt.Errorf("server.server_name is required")
	}
	if c.TLS.Cert == "" || c.TLS.Key == "" {
		return fmt.Errorf("tls.cert and tls.key are required")
	}
	if (c.TLS.ECHConfig == "") != (c.TLS.ECHKey == "") {
		return fmt.Errorf("tls.ech_config and tls.ech_key must be set together")
	}
	if c.TLS.CoverProxy != "" {
		if _, err := parseCoverOrigin(c.TLS.CoverProxy); err != nil {
			return err
		}
	}
	if c.TUN.Name == "" {
		return fmt.Errorf("tun.name is required")
	}
	if c.TUN.MTU <= 0 {
		c.TUN.MTU = 1369
	}
	if c.Network.TunAddr == "" {
		return fmt.Errorf("network.tun_addr is required")
	}
	if c.Network.PoolCIDR == "" {
		return fmt.Errorf("network.pool_cidr is required")
	}
	if c.Network.Route == "" {
		c.Network.Route = "0.0.0.0/0"
	}
	v6Pool := c.Network.PoolCIDRV6 != ""
	v6Tun := c.Network.TunAddrV6 != ""
	if v6Pool != v6Tun {
		return fmt.Errorf("network.tun_addr_v6 and network.pool_cidr_v6 must be set together")
	}
	if v6Pool && c.Network.RouteV6 == "" {
		c.Network.RouteV6 = "::/0"
	}
	return nil
}
