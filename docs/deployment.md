# Deploy PairSSH

This walkthrough pairs a Windows client named `desk` with a Linux VM named
`reports`. Only the VM listens. Either binary can also run on macOS.
Use a trusted build and its matching `SHA256SUMS`. Choose `amd64` for x86-64
or `arm64` for 64-bit Arm. Stop if a checksum or setup command fails.

## Plan the route

Replace all example addresses, names and public keys before connecting.

| Setting | Example | How to choose it |
| --- | --- | --- |
| Server `listen` | `192.0.2.10:24822` | An address assigned to the VM. Check with `ip -br addr`. |
| Client `address` | `reports.example.com:24822` | DNS name and port reachable from the client. |
| Server `sources` | `["198.51.100.27/32"]` | Client source IP as seen by the VM, often the client's NAT gateway. |

If the provider translates a public address to the VM's private interface,
bind the private address and point DNS at the public endpoint. An existing
VPN can supply both addresses instead. PairSSH does not provision networking.
Restrict cloud and host firewall rules to the intended TCP port and sources.
For a roaming client, prefer a stable VPN address over broadening the allowlist.
See [configuration](configuration.md) for IPv6 and two-way pairing.

## 1. Initialize the VM

On a fresh Debian or Ubuntu VM with systemd, run these commands in the
download directory. Keep the unprivileged service account separate from the
owner of the read-only files.

```sh
grep '  pairssh-linux-amd64\.tar\.gz$' SHA256SUMS | sha256sum -c - &&
  tar -xzf pairssh-linux-amd64.tar.gz
sudo install -m 0755 pairssh pairsshd /usr/local/bin/
sudo useradd --system --user-group --home-dir /var/lib/pairssh --shell /usr/sbin/nologin pairssh
sudo install -d -m 0700 -o pairssh -g pairssh /var/lib/pairssh
sudo install -d -m 0750 -o root -g pairssh /srv/reports
sudo -u pairssh /usr/local/bin/pairssh -dir /var/lib/pairssh -init
```

Send the VM's **host_key** to the client over a trusted channel. Each side
keeps both PEM files locally. Repeating `-init` prints the public keys again
and creates only missing keys.

## 2. Pair the Windows client

Run in Windows PowerShell 5.1 or later in a fresh download directory.
Use a private user profile and inspect the directory ACL before generating
keys. Limit access to your account and trusted administrators or system accounts.

```powershell
$ErrorActionPreference = 'Stop'
$zip = 'pairssh-windows-amd64.zip'
$sum = (Get-FileHash $zip -Algorithm SHA256).Hash
if ((Get-Content .\SHA256SUMS) -notcontains "$sum  $zip") { throw 'Checksum mismatch' }
Expand-Archive $zip -DestinationPath .\pairssh-bin
Set-Location .\pairssh-bin
$dir = Join-Path $HOME '.config\pairssh'
New-Item -ItemType Directory -Path $dir | Out-Null
icacls $dir
```

```powershell
.\pairssh.exe -dir $dir -init
if ($LASTEXITCODE) { throw 'Key setup failed' }
$endpoint = Read-Host 'Server DNS name or IP with port'
$serverKey = Read-Host 'Verified server host_key including ssh-ed25519'
$config = @{
    name = 'desk'
    peers = @{ reports = @{ address = $endpoint; host_key = $serverKey } }
} | ConvertTo-Json -Depth 5
$file = Join-Path $dir 'config.json'
[IO.File]::WriteAllText($file, $config, [Text.UTF8Encoding]::new($false))
.\pairssh.exe -dir $dir -check
```

This writes UTF-8 without a byte order mark. Send the Windows **client_key**
from the initialization output to the VM administrator over a trusted channel.

## 3. Authorize the client and start the service

On the VM, save the following as `/var/lib/pairssh/config.json` with the
actual VM address, observed source IP and verified client public key.

```json
{
  "name": "reports",
  "listen": "192.0.2.10:24822",
  "share": "/srv/reports",
  "peers": {
    "desk": {
      "sources": ["198.51.100.27/32"],
      "client_key": "ssh-ed25519 <replace-with-client-public-key>"
    }
  }
}
```

```sh
sudo chown pairssh:pairssh /var/lib/pairssh/config.json
sudo chmod 0600 /var/lib/pairssh/config.json
sudo -u pairssh /usr/local/bin/pairsshd -dir /var/lib/pairssh -check
```

Save the unit below as `/etc/systemd/system/pairsshd.service`. It runs the
built-in commands with a read-only filesystem view. Review the sandbox
separately before enabling any external subsystem.

```ini
[Unit]
Description=PairSSH report reader
Wants=network-online.target
After=network-online.target

[Service]
User=pairssh
Group=pairssh
ExecStartPre=/usr/local/bin/pairsshd -dir /var/lib/pairssh -check
ExecStart=/usr/local/bin/pairsshd -dir /var/lib/pairssh
Restart=on-failure
RestartSec=10s
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now pairsshd.service
sudo systemctl status pairsshd.service
sudo ss -ltnp 'sport = :24822'
```

From the same Windows session, confirm the VM's actual hostname and virtual
root. A successful `pwd` prints `/`. A fresh share has an empty listing.

```powershell
.\pairssh.exe -dir $dir -time reports hostname
.\pairssh.exe -dir $dir reports pwd
.\pairssh.exe -dir $dir reports ls
```

## macOS foreground server

For an Apple silicon Mac, use the following in a fresh download directory.
Substitute `darwin-amd64` on Intel. Initialize a separate identity for this
server and point the client at its own address and verified host key.

```sh
grep '  pairssh-darwin-arm64\.tar\.gz$' SHA256SUMS | shasum -a 256 -c - &&
  tar -xzf pairssh-darwin-arm64.tar.gz
dir="$HOME/.config/pairssh"
mkdir -m 700 "$HOME/PairSSH-Share"
./pairssh -dir "$dir" -init
```

Adapt the server JSON above in `$dir/config.json`. Set `share` to the
absolute path printed by `echo "$HOME/PairSSH-Share"`. JSON does not expand
shell variables. Set `listen` and `sources` for the Mac's actual network.

```sh
./pairsshd -dir "$dir" -check && ./pairsshd -dir "$dir"
```

Press Ctrl+C to stop. A Windows server can use the same foreground commands
with `.\pairsshd.exe`, a dedicated share such as `C:/PairSSH-Share` and
a server configuration in its own private directory.

## Diagnose and roll back

- **Check passes but no listener** — `-check` runs offline. Compare the bind
  address with the active interface and inspect `sudo journalctl -u pairsshd -n 50`.
- **Timeout** — verify DNS, the translated port, routes and both firewalls.
  On Windows, `Test-NetConnection reports.example.com -Port 24822` checks TCP only.
- **Disconnected or authentication failed** — compare the observed source,
  device name and both public keys. Verify any host key change independently.
- **Upgrade** — retain the previous verified binaries and configuration privately.
  Check the new binaries with `-version` and `-check` before restarting.
  If verification fails, restore the previous binaries and matching configuration,
  restart with `sudo systemctl restart pairsshd` and repeat the hostname test.
  Keep the original keys. To retire the service, use
  `sudo systemctl disable --now pairsshd` and remove its dedicated firewall rules.
