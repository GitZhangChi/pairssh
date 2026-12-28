# Configuration reference

Both programs read one UTF-8 `config.json` without a byte order mark. Use a private directory. The file must be regular and at most 128 KiB. Unknown fields and trailing JSON values fail validation. Use a single definition for each key.

## Choose a role

| Role of this machine | Top-level fields | Fields on a peer |
| --- | --- | --- |
| Client | `name`, `peers` | `address`, `host_key` |
| Server | `name`, `listen`, `share`, `peers` | `sources`, `client_key` |
| Both | Server fields | Add either direction or both, per peer |

The device name becomes the SSH username. Match it exactly to the peer entry on the other side. Names are 1–63 ASCII characters, start with a letter or digit and otherwise allow letters, digits, dots, underscores and hyphens. Peer names must differ from the local name.

`pairssh -init` creates missing Ed25519 keys and emits JSON containing only public keys. Use `-init -key host` or `-init -key client` to print a single line. Copy the full verified `ssh-ed25519 …` line without extra options or comments. Use a different key for every identity. Keep `host.pem` and `client.pem` on the machine that generated them.

### Client

```json
{
  "name": "desk",
  "peers": {
    "reports": {
      "address": "reports.example.com:24822",
      "host_key": "ssh-ed25519 <reports-host-public-key>"
    }
  }
}
```

The operating system chooses the source address. A destination can be a DNS name, IPv4 literal or bracketed IPv6 literal and port 1–65535. Resolution happens when dialing. The host key stays pinned across DNS changes. Use ASCII DNS labels, including Punycode for international names.

### Alternate endpoints

If the same server is reachable through multiple routes, put the preferred endpoint first. For example, a laptop can try a private address followed by the server's VPN name. Replace the addresses and the pin with your own verified values.

```json
{
  "name": "desk",
  "peers": {
    "reports": {
      "address": "192.0.2.10:24822",
      "fallback_addresses": ["reports.vpn.example.org:24822"],
      "host_key": "ssh-ed25519 <reports-host-public-key>"
    }
  }
}
```

The optional list accepts one to three additional, distinct destinations. DNS and TCP attempts run in order. Each receives an equal share of the remaining time, so an immediate failure leaves time for the next route. All attempts and the single SSH handshake share the original `-timeout` budget.

Once any TCP connection succeeds, the route is fixed. A failed handshake, changed host key, rejected identity or interrupted command ends the attempt. There is no automatic replay. Choose endpoints that reach the same server, configure the server's actual observed sources, and keep its firewall restrictions. This setting provides neither a relay nor a new listener.

### Server

```json
{
  "name": "reports",
  "listen": "192.0.2.10:24822",
  "share": "/srv/reports",
  "peers": {
    "desk": {
      "sources": ["198.51.100.27", "203.0.113.16/29"],
      "client_key": "ssh-ed25519 <desk-client-public-key>"
    }
  }
}
```

- `listen` binds one specific local IP with a port from 1024 through 65535. Loopback is allowed. Wildcards, DNS names, link-local addresses, IPv6 zones and IPv4-mapped IPv6 addresses are rejected. Use a local interface address even when a NAT gateway advertises a different public endpoint.
- `sources` contains IPs or network-aligned CIDRs in the listener's address family. Specify the source observed by the server after any translation. A single IPv4 or IPv6 address is equivalent to a /32 or /128. Empty lists, /0, hostnames and ports are invalid. A server must authorize at least one inbound peer.
- `share` is an existing absolute directory, such as `C:/PairSSH-Share` on Windows. All authenticated clients can read the same tree. Use separate server instances for separate data sets. Do not share a parent of the configuration directory.
- Optional `services` define [registered subsystems](architecture.md#registered-subsystems). Only inbound peers can receive permission.

### Opt-in shell access

Shell and general command execution are disabled by default. Set `"shell": true` on an inbound peer in the server's `config.json` to authorize interactive PTY shells and remote OS commands for that specific peer, and optionally set `"shell": true` on the matching outbound peer in the client's `config.json` so `pairssh <peer>` and `pairssh <peer> <cmd>` default to shell mode.

Optional top-level server `shell` settings override the default OS shell:

```json
{
  "shell": {
    "program": "/bin/zsh",
    "args": ["-l"],
    "exec": ["-c"]
  }
}
```

Use `-builtin` on the client to run sandboxed built-in commands even against a shell-enabled peer, or `-sh` / `-t` / `-T` to explicitly request shell mode and PTY allocation.

### Two-way IPv6 example

Here `west` may call `east` and accepts connections from `east`. On the second device, swap names, addresses and public keys. IPv6 brackets belong around the address when a port follows. An outbound destination can use a different address family from the local listener.

```json
{
  "name": "west",
  "listen": "[2001:db8:1::10]:24822",
  "share": "/srv/reports",
  "peers": {
    "east": {
      "address": "[2001:db8:2::20]:24822",
      "host_key": "ssh-ed25519 <east-host-public-key>",
      "sources": ["2001:db8:2::20"],
      "client_key": "ssh-ed25519 <east-client-public-key>"
    }
  }
}
```

## Check, connect and rotate

`pairssh -check` validates the client configuration and reads the client key. `pairsshd -check` validates the server configuration, reads the host key and checks the shared directory. The checks do not bind, connect or run a job. Script digests are checked at invocation. Restart the server after changing its configuration. Revocation requires closing old connections as well.

To replace a compromised identity, stop its use and remove its grants. Generate new keys in a fresh private directory on the affected machine. Verify new public keys out of band and update affected peers. Never suppress a host key mismatch to restore connectivity.

## Existing installations

Directory precedence is `-dir`, `PAIRSSH_DIR`, `HSSH_DIR`, then `~/.config/pairssh`. If the new directory does not exist, an existing `~/.config/hssh` is reused. A new directory takes precedence even if incomplete. For deterministic service startup, pass an explicit absolute directory. Nothing is automatically moved, copied or rekeyed.

The legacy top-level `address` keeps the original private or loopback IPv4 restrictions, binds outbound traffic to that interface and pins each source to its peer's IPv4 address. Both public keys and ports of at least 1024 are required. Do not mix it with `listen`, `sources` or `fallback_addresses`. When a laptop leaves this network, the legacy client cannot bind its address. The server waits for its configured address to return.

To migrate a two-way configuration, change the top-level `address` to `listen`. Add a `sources` list to each inbound peer, initially using its old IP without the port. Check the route selected by the OS, especially on multi-interface hosts. Preserve both peer keys and the existing `share`. Validate and test each direction before retiring the prior binaries. Existing paired SSH installations can upgrade one side at a time.
