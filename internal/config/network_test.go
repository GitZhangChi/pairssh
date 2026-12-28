package config

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testKeys(t *testing.T) Keys {
	t.Helper()
	keys, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestDirectionalConfig(t *testing.T) {
	client, host, pair := testKeys(t), testKeys(t), testKeys(t)
	out := Peer{
		Address: "node.example.org:443", Keys: Keys{Host: host.Host},
		FallbackAddresses: []string{"192.0.2.1:2222", "[2001:db8::10]:2222", "node.example.org:8443"},
	}
	in := Peer{Sources: []string{"192.0.2.4", "198.51.100.0/24"}, Keys: Keys{Client: client.Client}}
	cfg := Config{Name: "node", Peers: map[string]Peer{"out": out}}
	if err := cfg.Validate(); err != nil || cfg.ListenAddress() != "" || len(cfg.SourcePrefixes(out)) != 0 {
		t.Fatalf("outbound-only: %v", err)
	}

	cfg.Listen, cfg.Share = "203.0.113.42:24822", t.TempDir()
	if cfg.Validate() == nil {
		t.Fatal("listener without an inbound identity")
	}
	cfg.Peers["in"] = in
	cfg.Peers["both"] = Peer{Keys: pair, Address: "[2001:db8::8]:2222", Sources: []string{"192.0.2.9/32"}}
	programs := t.TempDir()
	cfg.Services = map[string]Service{"read": {
		Program: filepath.Join(programs, "program"), Script: filepath.Join(programs, "script"),
		SHA256: strings.Repeat("a", 64), Allow: []string{"in", "both"},
	}}
	dir := t.TempDir()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{netip.MustParsePrefix("192.0.2.4/32"), netip.MustParsePrefix("198.51.100.0/24")}
	if got.ListenAddress() != cfg.Listen || !slices.Equal(got.SourcePrefixes(got.Peers["in"]), want) || len(got.SourcePrefixes(got.Peers["out"])) != 0 {
		t.Fatal("wrong inbound policy")
	}
	if !slices.Equal(got.Peers["out"].FallbackAddresses, out.FallbackAddresses) {
		t.Fatal("route order changed during load")
	}
	got.Services["read"].Allow[0] = "out"
	if got.Validate() == nil {
		t.Fatal("subsystem granted to an outbound-only peer")
	}
	cfg.Peers["in"] = Peer{Keys: Keys{Client: host.Host}, Sources: in.Sources}
	if cfg.Validate() == nil {
		t.Fatal("duplicate identity across peer directions")
	}
}

func TestInboundAndLegacyConfig(t *testing.T) {
	keys := testKeys(t)
	peer := Peer{Sources: []string{"2001:db8::2", "2001:db8:2::/64"}, Keys: Keys{Client: keys.Client}}
	cfg := Config{Name: "a", Listen: "[2001:db8::1]:1024", Share: t.TempDir(), Peers: map[string]Peer{"b": peer}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{netip.MustParsePrefix("2001:db8::2/128"), netip.MustParsePrefix("2001:db8:2::/64")}
	if !slices.Equal(cfg.SourcePrefixes(peer), want) {
		t.Fatal("wrong IPv6 policy")
	}

	cfg.Address = "10.0.0.4:24822"
	legacy := Peer{Address: "10.0.0.7:24822", Keys: keys}
	cfg.Peers["b"] = legacy
	if cfg.Validate() == nil {
		t.Fatal("mixed listener formats")
	}
	cfg.Listen = ""
	if err := cfg.Validate(); err != nil || cfg.ListenAddress() != cfg.Address {
		t.Fatalf("legacy listener: %v", err)
	}
	if !slices.Equal(cfg.SourcePrefixes(legacy), []netip.Prefix{netip.MustParsePrefix("10.0.0.7/32")}) {
		t.Fatal("legacy address no longer pinned")
	}
	for _, bad := range []Peer{
		{Address: legacy.Address, Keys: keys, Sources: []string{"10.0.0.0/24"}},
		{Address: legacy.Address, Keys: keys, FallbackAddresses: []string{"10.0.0.8:24822"}},
		{Address: legacy.Address, Keys: Keys{Host: keys.Host}},
		{Address: legacy.Address, Keys: Keys{Client: keys.Client}},
		{Address: "198.51.100.9:24822", Keys: keys},
		{Address: "host.example.org:24822", Keys: keys},
		{Address: "10.0.0.7:22", Keys: keys},
	} {
		cfg.Peers["b"] = bad
		if cfg.Validate() == nil {
			t.Fatal("accepted invalid legacy peer")
		}
	}
}

func TestInvalidFallbacks(t *testing.T) {
	keys := testKeys(t)
	cfg := Config{Name: "desk", Peers: make(map[string]Peer)}
	for _, routes := range [][]string{
		{}, {"a:1", "b:2", "c:3", "d:4"}, {""}, {"a:1", "bad address:22"},
		{"0.0.0.0:22"}, {"[::]:22"}, {"host:0"}, {"api.example.org:443"},
		{"API.example.ORG.:0443"}, {"b:2", "b:2"},
		{"[2001:db8::1]:22", "[2001:0db8::1]:22"},
	} {
		cfg.Peers["node"] = Peer{Address: "api.example.org:443", Keys: Keys{Host: keys.Host}, FallbackAddresses: routes}
		if cfg.Validate() == nil {
			t.Errorf("accepted invalid fallbacks %q", routes)
		}
	}
	cfg.Listen, cfg.Share = "127.0.0.1:24822", t.TempDir()
	cfg.Peers["node"] = Peer{Sources: []string{"127.0.0.1"}, Keys: Keys{Client: keys.Client}, FallbackAddresses: []string{"a:1"}}
	if cfg.Validate() == nil {
		t.Fatal("accepted fallbacks for inbound-only peer")
	}
}

func TestInvalidNetworkConfig(t *testing.T) {
	keys := testKeys(t)
	in := Peer{Sources: []string{"192.0.2.4"}, Keys: Keys{Client: keys.Client}}
	cfg := Config{Name: "a", Listen: "10.0.0.2:24822", Share: t.TempDir(), Peers: map[string]Peer{"b": in}}
	for _, listen := range []string{
		"", ":24822", "0.0.0.0:24822", "[::]:24822", "localhost:24822", "[::ffff:10.0.0.1]:24822",
		"10.0.0.2:1023", "10.0.0.2:65536", "224.0.0.1:24822", "255.255.255.255:24822",
	} {
		bad := cfg
		bad.Listen = listen
		if bad.Validate() == nil {
			t.Errorf("accepted listener %q", listen)
		}
	}
	for _, sources := range [][]string{
		nil, {}, {""}, {"192.0.2.4", "*"}, {"192.0.2.1/24"}, {"0.0.0.0/0"}, {"0.0.0.0"}, {"0.0.0.0/32"},
		{"host.example.org"}, {"[::1]"}, {"2001:db8::1"}, {"::ffff:192.0.2.4"}, {"239.1.1.1"}, {"192.0.2.1:1"},
	} {
		cfg.Peers["b"] = Peer{Keys: in.Keys, Sources: sources}
		if cfg.Validate() == nil {
			t.Errorf("accepted sources %q", sources)
		}
	}
	cfg.Peers["b"] = in
	other := testKeys(t)
	for _, bad := range []Peer{
		{}, {Address: "node:22"}, {Keys: Keys{Host: other.Host}}, {Sources: in.Sources},
		{Keys: other, Address: "bad/host:22", Sources: in.Sources},
	} {
		cfg.Peers["other"] = bad
		if cfg.Validate() == nil {
			t.Fatal("accepted incomplete peer")
		}
	}
	delete(cfg.Peers, "other")
	cfg.Share = ""
	if cfg.Validate() == nil {
		t.Fatal("listener without share")
	}
	cfg.Listen = ""
	if cfg.Validate() == nil {
		t.Fatal("inbound peer without listener")
	}
}

func TestDestination(t *testing.T) {
	for _, value := range []string{"localhost:1", "API.Example.org.:443", "xn--bcher-kva.example:22", "192.0.2.5:65535", "[::1]:24822", "[2001:db8::1]:22"} {
		if !destination(value) {
			t.Errorf("rejected %q", value)
		}
	}
	for _, value := range []string{
		"host", "host:ssh", "host:65536", "host:0", "host:+1", ":22", "*:22", "[host]:22",
		"0.0.0.0:22", "[::]:22", "224.0.0.1:22", "[ff02::1]:22", "[fe80::1%eth0]:22", "[::ffff:192.0.2.4]:22",
		"2001:db8::1:22", "127.1:22", "192.0.2.300:22", "user@host:22", "-node:22", "node-:22", "bad..node:22",
		"bad_node:22", strings.Repeat("x", 64) + ":22", strings.Repeat("123456789.", 26) + "org:22",
	} {
		if destination(value) {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestInvalidIPv6Sources(t *testing.T) {
	for _, value := range []string{"::/0", "::", "ff02::1", "fe80::1%eth0", "2001:db8::1%eth0", "::ffff:192.0.2.1/128", "2001:db8::f/64"} {
		if sourcePrefix(value).IsValid() {
			t.Errorf("accepted source %q", value)
		}
	}
}
