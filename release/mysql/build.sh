#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
bin=${1:?pass an output directory for the Linux binaries}
mkdir -p "$bin"
bin=$(cd "$bin" && pwd)
export GOOS=linux CGO_ENABLED=0
go -C fileserver build -trimpath -mod=readonly -o "$bin/seaf-server-go" ./cmd/seafserver
go -C fileserver build -trimpath -mod=readonly -o "$bin/fileserver" .
go -C fileserver build -trimpath -mod=readonly -o "$bin/seafile-controller" ./cmd/seafilecontroller
go -C fileserver build -trimpath -mod=readonly -o "$bin/seaf-fsck" ./cmd/seaffsck
go -C fileserver build -trimpath -mod=readonly -o "$bin/seafserv-gc" ./cmd/seafservgc
go -C fileserver build -trimpath -mod=readonly -o "$bin/seaf-fuse" ./cmd/seaffuse
go -C notification-server build -trimpath -mod=readonly -o "$bin/notification-server" .
