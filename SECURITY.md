# Security policy

Report suspected vulnerabilities privately through [GitHub security advisories](https://github.com/GitZhangChi/pairssh/security/advisories/new). Include the version, operating system, expected behavior and a redacted reproducer. Keep keys, account names, real network addresses, full configurations, job data and logs out of public issues.

## Deployment boundaries

- Use a dedicated unprivileged account. Bind one specific interface and restrict both host and cloud firewalls to approved sources. A VPN address is useful for roaming devices. An IP range can contain multiple machines. PairSSH also checks the peer name and a distinct Ed25519 key.
- Verify the other device's public key through a trusted independent channel. DNS supplies the route. The pinned key identifies the host. Keep each private key local. On Unix, use mode 0700 on the configuration directory and 0600 on the files. On Windows, restrict inherited ACLs before initialization. The application does not enforce Windows ACLs.
- Use a separate directory with trusted parents for the share. All inbound peers can read its eligible files. Exclude credentials, configuration, mounts, hard links to private files, devices and other special files. Never share a home or filesystem root. Keep the directory tree under trusted administration.
- Built-ins are read-only. Optional subsystems and opt-in per-peer `"shell": true` grants run as the service account **outside the shared directory boundary**. Keep `"shell"` disabled (the default) for restricted accounts; only enable it for trusted administrative peers with strict source allowlists and pinned Ed25519 keys. For subsystems, allow only narrowly scoped programs, restrict their inputs and protect the interpreter, script and parent directories from modification. A script digest detects content changes at check time. It cannot prevent replacement by a local writer.
- Changes to peer grants take effect on restart. A timeout can leave a job partially complete. Check its state before retrying. The connection limit and timeouts do not guarantee availability under load.

Use [the deployment guide](docs/deployment.md) to verify the listener, file permissions and network path. No automated update, relay or credential recovery service is included.
