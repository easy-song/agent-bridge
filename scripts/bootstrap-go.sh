#!/bin/sh
# Install a verified Go toolchain under .tools on Apple Silicon.
set -eu
cd "$(dirname "$0")/.."
if command -v go >/dev/null; then go version; exit; fi
if [ -x .tools/go/bin/go ]; then .tools/go/bin/go version; exit; fi
if [ "$(uname -sm)" != "Darwin arm64" ]; then
  echo "Install Go 1.24+ and a C compiler for this platform." >&2
  exit 1
fi
mkdir -p .tools
tmp=$(mktemp -d .tools/download.XXXXXXXX)
trap 'rm -rf "$tmp"' EXIT
curl --fail --location --retry 2 https://dl.google.com/go/go1.27.5.darwin-arm64.tar.gz -o "$tmp/go.tgz"
echo "fc3e42ad253316ca380b8c79650e5949a2070035240bcba14020400eef19d2b0  $tmp/go.tgz" | shasum -a 256 -c -
tar -C "$tmp" -xzf "$tmp/go.tgz"
mv "$tmp/go" .tools/go
.tools/go/bin/go version
