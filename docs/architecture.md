# How a request runs

The two commands use [Go SSH](https://pkg.go.dev/golang.org/x/crypto/ssh) directly. Built-ins have no dependency on a system SSH client, SSH agent, shell or interpreter.

```text
pairssh                          pairsshd
   |--- TCP to the configured endpoint --->|  check source against inbound networks
   |<-- SSH handshake and host key --------|  client pins the server's Ed25519 key
   |--- signed device authentication ----->|  check name, source and client key together
   |--- session channel + exec ----------->|  built-in command in a virtual directory
   |<-- stdout, stderr, exit status -------|
   |--- next session on the same TCP ----->|  same working directory
```

The initial source filter precedes the SSH handshake. The server checks the source again against the **specific authenticated peer**. A peer with only a dialing address has no inbound grant. The server accepts at most 24 connections, allows 10 seconds for the handshake and limits an authenticated connection to an hour. Requests run sequentially within a connection.

Only session channels with `exec` or a registered `subsystem` are accepted. No shell, environment injection, PTY or forwarding requests are supported. File commands use [os.Root](https://pkg.go.dev/os#Root) and virtual slash-separated paths. Their safety also depends on the [contents of the shared directory](../SECURITY.md).

## Registered subsystems

Add a `services` object alongside `peers` on the server. The following fragment illustrates a fixed export job. Supply real absolute paths and the lowercase SHA-256 digest of the reviewed script. The script must be a regular file no larger than 4 MiB.

```json
{
  "services": {
    "export": {
      "program": "/usr/bin/python3",
      "args": ["-I", "-B"],
      "script": "/opt/reports/export.py",
      "after": [],
      "sha256": "<64 lowercase hex digits>",
      "allow": ["desk"]
    }
  }
}
```

`pairssh -service export reports` sends only the service name. The server checks the device allowlist and the file digest, then invokes `program` with `args`, `script` and `after` in that order. The client cannot change those arguments. The program is responsible for interpreting the request stream, authorizing each operation and limiting resource use.

Stdin is half-closed at EOF. Both output streams drain concurrently before the exit status is returned. On timeout the server terminates the immediate child and closes the SSH transport and output pipes. A descendant may survive. Use OS-level process supervision if the job spawns children. The 55-minute service timeout is also bounded by the remaining connection lifetime.

## Timing and failures

The client defaults to a 10-second connection budget shared by DNS, TCP and the SSH handshake. Each built-in command receives a separate timeout of the same length. Set `-timeout 20s` before the peer name to adjust these budgets. The client never retries a command after disconnecting.

| Exit | Meaning |
| --- | --- |
| 0 | Success |
| 1 | Operation failed |
| 2 | Invalid input or configuration |
| 130 | Interrupted by the client |
| 255 | Connection or protocol failure |

A registered job can return its own nonzero exit status. Batch input stops at the first failure. Use `-time` for human-readable diagnostics or `-trace` for a single built-in command. Timing goes to stderr and does not include the command text.

| Trace fields | What they measure in microseconds |
| --- | --- |
| `entry_unix_us`, `end_unix_us` | Wall-clock anchors around CLI processing |
| `config_us`, `keys_setup_us` | Loading configuration and preparing the authenticated connection |
| `tcp_us`, `ssh_auth_us` | Dial including DNS, then SSH negotiation and authentication |
| `command_us` | Session open through the final status |
| `first_stdout_us`, `stdout_us`, `status_tail_us` | Wait for first output, write interval, remaining command time. Omitted for empty stdout |
| `close_us`, `total_us` | Connection cleanup and total CLI time |

Durations use the local monotonic clock. Compare a fresh connection with repeated commands on a single connection using a disposable loopback server.

```sh
go test ./internal/server -run '^$' -bench BenchmarkHostname -benchmem
```

The benchmark excludes process startup and real network latency. For end-to-end measurements, time a fresh CLI process on each sample and record both platforms, transport and network conditions.
