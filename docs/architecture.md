# How a request runs

The two commands use [Go SSH](https://pkg.go.dev/golang.org/x/crypto/ssh) directly. Built-ins have no dependency on a system SSH client, SSH agent, shell or interpreter.

```text
pairssh                          pairsshd
   |--- TCP to the configured endpoint --->|  check source against inbound networks
   |<-- SSH handshake and host key --------|  client pins the server's Ed25519 key
   |--- signed device authentication ----->|  check name, source and client key together
   |--- channel open with command -------->|  built-in command in a virtual directory
   |<-- stdout, stderr, exit status -------|
   |--- next session on the same TCP ----->|  same working directory
```

The initial source filter precedes the SSH handshake. The server checks the source again against the **specific authenticated peer**. A peer with only a dialing address has no inbound grant. The server accepts at most 24 connections and allows 10 seconds for the handshake. The one-hour connection limit applies to peers without shell access. Connections with shell access use keepalives instead. Requests run sequentially within a connection.

Once the host key and client identity are verified, the client checks the server's SSH identification string. A server advertising `SSH-2.0-PairSSH_3` supports the `exec-v1@gitzhangchi.github.io` channel. Its open payload is one SSH string of up to 4,096 bytes. The server accepts the channel and dispatches the built-in immediately, saving the separate `exec` request round trip. The reply uses standard channel data, extended data for stderr and one `exit-status`. A missing or ambiguous status is a transport error.

Other servers receive standard `session` then `exec` messages. The choice is made before a command is sent. A rejected channel or lost reply never triggers a second attempt. Both paths use the same built-in dispatcher and working directory. Each client connection processes one request at a time. Overlapping calls fail with `client.ErrBusy` to protect the working directory and deadline.

Registered subsystems always require a separate `session` and an authorized `subsystem` request. The built-in channel cannot dispatch them. Built-in file commands use [os.Root](https://pkg.go.dev/os#Root) and virtual slash-separated paths. Their safety also depends on the [contents of the shared directory](../SECURITY.md).

## Shell sessions

The server requires an explicit `"shell": true` grant for each peer that can run OS commands. The client sends optional environment hints in order on the session channel without requesting individual replies. The server filters them against its allowlist. A write failure stops setup. PTY allocation and shell or command execution still require acknowledgments.

For piped commands, empty or exhausted input sends EOF while both output streams continue to drain. A local read failure aborts the channel and the client reports an error. The client never retries the command.

## JSON Lines

`pairssh -jsonl reports` keeps a single process and SSH connection open for a script. Each UTF-8 line is one JSON object with exactly one `command` string. The encoded line must fit the 64 KiB scanner buffer including its newline. The decoded command follows the 4,096-byte, single-line built-in rules. Write one request and read its response before sending the next, to keep both pipes flowing.

Each reply has numeric `status` and string `stdout` and `stderr`. Newlines inside the strings are escaped. Empty output still produces a response. Each stream is limited to 8 MiB before JSON encoding. A failed built-in returns a nonzero status without closing the stream. The caller must inspect each reply, including for `cd`. Plain batch mode still stops on the first error.

Close stdin to finish with exit 0. Malformed input exits 2, interruption exits 130 and transport or output failure exits 255. A request without a complete reply has an unknown outcome. There is no reconnect, retry or local command listener. The peer's connection limit still applies. This mode accepts `-dir` and `-timeout` and is mutually exclusive with timing, service and offline modes.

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

The client defaults to a 10-second connection budget shared by DNS, TCP, any [alternate endpoints](configuration.md#alternate-endpoints) and the SSH handshake. Each built-in command receives a separate timeout of the same length. Set `-timeout 20s` before the peer name to adjust these budgets. The client never retries a command after disconnecting.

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
| `command_us` | Channel open through the final status |
| `first_stdout_us`, `stdout_us`, `status_tail_us` | Wait for first output, write interval, remaining command time. Omitted for empty stdout |
| `close_us`, `total_us` | Connection cleanup and total CLI time |

Durations use the local monotonic clock. Compare a fresh connection with repeated commands on a single connection using a disposable loopback server.

```sh
go test ./internal/server -run '^$' -bench BenchmarkHostname -benchmem
```

The benchmark excludes process startup and real network latency. For end-to-end measurements, time a fresh CLI process on each sample and record both platforms, transport and network conditions.
