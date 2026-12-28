#!/bin/sh
set -eu
CDPATH='' cd "$(dirname "$0")/.."
export CGO_ENABLED=0 GOTOOLCHAIN=local GOWORK=off GOPROXY=off GONOPROXY=none
unset GOOS GOARCH

version=${VERSION:-dev}
case "$version" in
    *[!A-Za-z0-9._+-]*) echo "Invalid VERSION: use letters, digits, dots, underscores, plus or minus" >&2; exit 2 ;;
esac
flags="-s -w -X github.com/GitZhangChi/pairssh/internal/version.Version=$version"
mkdir -p dist
stage=$(mktemp -d dist/.build.XXXXXX)
trap 'rm -rf "$stage"' EXIT

set -- linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64 windows-arm64
for target do
    os=${target%-*}
    arch=${target#*-}
    ext=
    if [ "$os" = windows ]; then ext=.exe; fi
    for app in pairssh pairsshd; do
        GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="$flags" \
            -o "$stage/$app-$target$ext" "./cmd/$app"
    done
done

go run ./scripts/package.go "$stage" "$@"
(
    cd "$stage"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum pairssh-* pairsshd-* > SHA256SUMS
    else
        shasum -a 256 pairssh-* pairsshd-* > SHA256SUMS
    fi
)
mv "$stage"/pairssh-* "$stage"/pairsshd-* "$stage/SHA256SUMS" dist/
