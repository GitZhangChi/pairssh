// Package wire declares the SSH application profile shared by the two ends.
package wire

import "golang.org/x/crypto/ssh"

const Version = "SSH-2.0-PairSSH_2"

// MaxCommandBytes excludes the SSH string length prefix.
const MaxCommandBytes = 4096

type Request struct{ Value string }
type Exit struct{ Status uint32 }

func Algorithms() ssh.Config {
	a := ssh.SupportedAlgorithms()
	return ssh.Config{KeyExchanges: a.KeyExchanges, Ciphers: a.Ciphers, MACs: a.MACs}
}
