# Contributing to PairSSH

Start with the [protocol](docs/architecture.md) and [configuration rules](docs/configuration.md). Keep a change focused on one observable outcome. Include a reproducible example, expected behavior, tested operating systems and any compatibility impact in your pull request.

Use Go 1.26 or newer. Run these checks from the repository root.

```sh
go mod download
go mod verify
gofmt -l cmd internal scripts
go vet ./...
go test ./...
go test -race ./...
VERSION=dev sh scripts/build.sh
(cd dist && shasum -a 256 -c SHA256SUMS)
```

On Windows, run the standard tests natively. The race detector needs a supported toolchain. The archive script runs on Linux and macOS. On Linux, `sha256sum -c SHA256SUMS` also verifies the manifest. A release archive contains both binaries, the license, third-party notices and the manuals.

Tests use disposable keys, temporary directories and loopback listeners. Never include real devices, user credentials, private scripts or production endpoints in fixtures. Cover rejected inputs, path boundaries and failure statuses. For transport changes, test both source filtering and peer authentication. For subsystem changes, cover authorization, byte preservation, cancellation and exit status.

CI runs on Linux, macOS and Windows and builds six OS and architecture combinations. See [security reporting](SECURITY.md) for private disclosures. Contributions are distributed under the [MIT license](LICENSE).
