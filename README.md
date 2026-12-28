# PairSSH

[简体中文](README.zh-CN.md) · [Configuration](docs/configuration.md) · [Cloud & desktop setup](docs/deployment.md) · [Security](SECURITY.md)

[![CI](https://github.com/GitZhangChi/pairssh/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/GitZhangChi/pairssh/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Read files and run preconfigured jobs over SSH without granting a shell.** PairSSH ships a client and a server for Linux, macOS and Windows. Pair devices with public keys, choose a directory to share, and restrict each client to known source addresses.

For example, give a support laptop access to a cloud VM's exported status reports. The laptop needs no listening port or system SSH account. The VM can sit behind a public DNS name or on a VPN.

```console
$ pairssh reports hostname
reports-01
$ printf 'cd daily\npwd\ncat status.txt\n' | pairssh reports
/daily
Backup completed
```

The three commands share one authenticated connection and one working directory. A new connection starts at `/`. Built-ins run inside the server process. There is no shell, PTY, port forwarding or agent forwarding.

## Get the binaries

| Platform | x86-64 | Arm64 |
| --- | --- | --- |
| Linux | `linux-amd64` | `linux-arm64` |
| macOS | `darwin-amd64` | `darwin-arm64` |
| Windows | `windows-amd64` | `windows-arm64` |

Download the archive for your platform and `SHA256SUMS` from [GitHub Releases](https://github.com/GitZhangChi/pairssh/releases/latest). [Verify and unpack it](docs/deployment.md) in a fresh directory. Each archive includes both programs and the manuals. To build from source with Go 1.26 or newer, run these commands in the checkout.

```sh
go mod download
go mod verify
go build -o . ./cmd/pairssh ./cmd/pairsshd
```

## Try it on one machine

Run this block in a POSIX shell beside the binaries. It creates two disposable identities and a sample report. The listener uses only IPv4 loopback. The subshell stops its own server and removes the demo directory on exit. For Windows PowerShell or a real VM, follow the [deployment guide](docs/deployment.md).

```sh
(
  set -eu
  demo=$(mktemp -d)
  demo=$(cd "$demo" && pwd -P)
  pid=
  trap 'if [ -n "${pid:-}" ]; then kill "$pid" 2>/dev/null || true; wait "$pid" || true; fi; rm -rf "$demo"' EXIT
  mkdir "$demo/share"
  printf 'Backup completed\n' > "$demo/share/status.txt"
  host=$(./pairssh -dir "$demo/server" -init -key host)
  client=$(./pairssh -dir "$demo/client" -init -key client)
  cat > "$demo/server/config.json" <<JSON
{
  "name": "reports", "listen": "127.0.0.1:24822", "share": "$demo/share",
  "peers": { "desk": { "sources": ["127.0.0.1"], "client_key": "$client" } }
}
JSON
  cat > "$demo/client/config.json" <<JSON
{
  "name": "desk",
  "peers": { "reports": { "address": "127.0.0.1:24822", "host_key": "$host" } }
}
JSON
  ./pairsshd -dir "$demo/server" -check
  ./pairssh -dir "$demo/client" -check
  ./pairsshd -dir "$demo/server" &
  pid=$!
  sleep 1
  printf 'pwd\nls\ncat status.txt\n' | ./pairssh -dir "$demo/client" reports
)
```

Expect `/`, `status.txt` and `Backup completed`. If the port is in use, change it in both JSON blocks.

## Connect two machines

1. On the server, run `pairssh -init -key host`. On the client, run `pairssh -init -key client`. Exchange only these public lines over a trusted channel. Repeating initialization preserves existing keys.
2. Save each side's [config.json](docs/configuration.md) under `~/.config/pairssh`. The server listens on one local IP and permits the client's source IP or CIDR. The client dials a DNS name, IPv4 address or bracketed IPv6 address and checks the pinned server key.
3. Run `pairsshd -check` and then `pairsshd` on the server. Run `pairssh -check` and then `pairssh reports hostname` on the client. Both checks work offline.

Keep cloud and host firewalls restricted to the same sources. The two endpoints need a working TCP route. PairSSH does not provide a relay or configure NAT.

## Everyday commands

| Command | Result |
| --- | --- |
| `pairssh reports` | Interactive prompt with `help` and `exit` |
| `pairssh reports ls daily` | Sorted directory listing |
| `pairssh reports cat "daily/status report.txt"` | UTF-8 text from the shared tree |
| `pairssh -time reports whoami` | Service account on stdout, timings on stderr |
| `pairssh -trace reports hostname` | Per-stage JSON timings on stderr |
| `pairssh -service export reports` | Binary streams for an explicitly registered job |

Built-ins are `hostname`, `whoami`, `pwd`, `cd`, `ls`, `cat` and `echo`. Use `/` on all platforms. Each command is limited to 4,096 bytes and file or listing output to 8 MiB. Batch mode stops at the first error. Subsystems are disabled by default and run with the service account's privileges when enabled.

## Opt-in interactive shell and command execution

OS shell access is disabled by default. When a server explicitly sets `"shell": true` on an inbound peer, that peer may open an interactive PTY shell (`pairssh <peer>`) or execute general commands (`pairssh <peer> "<cmd>"`) with full binary stdin/stdout/stderr streaming and exit codes. Use `-sh` / `-t` / `-T` to control shell and PTY mode, or `-builtin` to force sandboxed read-only built-ins. See [configuration](docs/configuration.md#opt-in-shell-access).

## Reuse a client in a script

Launching a fresh process for each command can dominate latency, especially on Windows. With the current source build, start `pairssh -jsonl reports` once. Write a JSON object and a newline, flush stdin, then read one response line. Check each `status` before continuing. Close stdin to exit. No background service is installed on the client.

```sh
printf '%s\n' '{"command":"pwd"}' '{"command":"echo ready"}' | pairssh -jsonl reports
```

```jsonl
{"status":0,"stdout":"/\n","stderr":""}
{"status":0,"stdout":"ready\n","stderr":""}
```

This works with v0.1.0 servers. Upgrading both ends also removes one network round trip per built-in. See [the stream contract](docs/architecture.md#json-lines) and [alternate endpoints for roaming clients](docs/configuration.md#alternate-endpoints).

[Protocol and performance](docs/architecture.md) · [Contributing](CONTRIBUTING.md) · [MIT license](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md)
