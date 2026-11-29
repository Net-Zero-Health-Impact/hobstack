#!/usr/bin/env bash
# Local build with the version from git (git describe): e.g. 1.0.0 on a tag, 1.0.0-3-g657c1cf after it.
# Without a version (plain go build) the binary is "dev" and does not propose updates on its own.
set -euo pipefail
cd "$(dirname "$0")/.."
version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
version="${version#v}"
go build -ldflags "-X hobstack/internal/config.Version=${version}" -o "${1:-hobstack}" ./cmd/hobstack
echo "built ${1:-hobstack} ${version}"
