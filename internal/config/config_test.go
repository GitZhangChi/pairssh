package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestInitAndStrictLoad(t *testing.T) {
	dir := t.TempDir()
	a, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Init(dir)
	if err != nil || a != again || a.Client == a.Host {
		t.Fatal("key reuse or replacement")
	}
	pair, err := Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Name: "one", Address: "127.0.0.1:24822", Share: t.TempDir(), Peers: map[string]Peer{"two": {Keys: pair, Address: "127.0.0.1:24823"}}}
	raw, _ := json.Marshal(cfg)
	file := filepath.Join(dir, "config.json")
	for _, invalid := range []string{string(raw) + "{}", `{"unknown":"field"}`, `{}`} {
		if err := os.WriteFile(file, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil {
			t.Fatalf("accepted bad config")
		}
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil || got.Dir != dir {
		t.Fatal(err)
	}
	for _, bad := range []string{"0.0.0.0:24822", "127.0.0.1:22", "192.0.2.1:24822", "*:24822", "host:2424", "[::]:24822"} {
		got.Address = bad
		if got.Validate() == nil {
			t.Errorf("accepted endpoint %s", bad)
		}
	}
	got.Address = cfg.Address
	got.Services = map[string]Service{"bad": {}}
	if got.Validate() == nil {
		t.Fatal("unconfigured subsystem accepted")
	}
	got.Services = nil
	got.Peers["clone"] = got.Peers["two"]
	if got.Validate() == nil {
		t.Fatal("duplicate identity accepted")
	}
}

func TestConfigDirectorySelection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HSSH_DIR", "")
	t.Setenv("PAIRSSH_DIR", "")
	active, legacy := filepath.Join(home, ".config", "pairssh"), filepath.Join(home, ".config", "hssh")
	if Directory() != active {
		t.Fatal("new installs must use pairssh")
	}
	if err := os.MkdirAll(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if Directory() != legacy {
		t.Fatal("existing identities were ignored")
	}
	if err := os.Mkdir(active, 0700); err != nil {
		t.Fatal(err)
	}
	if Directory() != active {
		t.Fatal("new directory must take precedence")
	}
	t.Setenv("HSSH_DIR", legacy)
	if Directory() != legacy {
		t.Fatal("legacy environment override ignored")
	}
	t.Setenv("PAIRSSH_DIR", home)
	if Directory() != home {
		t.Fatal("new environment override ignored")
	}
}
