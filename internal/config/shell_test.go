package config

import (
	"path/filepath"
	"testing"
)

func TestShellConfigValidation(t *testing.T) {
	keys := testKeys(t)
	cfg := Config{
		Name:   "srv",
		Listen: "127.0.0.1:24822",
		Share:  t.TempDir(),
		Shell: &ShellConfig{
			Program: filepath.Join(t.TempDir(), "sh"),
			Args:    []string{"-l"},
			Exec:    []string{"-c"},
		},
		Peers: map[string]Peer{
			"desk": {
				Sources: []string{"127.0.0.1"},
				Keys:    Keys{Client: keys.Client},
				Shell:   true,
			},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid shell config rejected: %v", err)
	}

	// Outbound-only config may set peer.Shell, but cannot set top-level shell.
	outCfg := Config{
		Name: "desk",
		Peers: map[string]Peer{
			"srv": {Address: "127.0.0.1:24822", Keys: Keys{Host: keys.Host}, Shell: true},
		},
	}
	if err := outCfg.Validate(); err != nil {
		t.Fatalf("outbound shell preference rejected: %v", err)
	}
	outCfg.Shell = &ShellConfig{Program: filepath.Join(t.TempDir(), "sh")}
	if outCfg.Validate() == nil {
		t.Fatal("accepted top-level shell without listen")
	}

	badProg := cfg
	badProg.Shell = &ShellConfig{Program: "relative/sh"}
	if badProg.Validate() == nil {
		t.Fatal("accepted relative shell program")
	}
	badArg := cfg
	badArg.Shell = &ShellConfig{Args: []string{"bad\x00arg"}}
	if badArg.Validate() == nil {
		t.Fatal("accepted NUL in shell args")
	}
	badExec := cfg
	badExec.Shell = &ShellConfig{Exec: []string{"-c\x00"}}
	if badExec.Validate() == nil {
		t.Fatal("accepted NUL in shell exec args")
	}
}
