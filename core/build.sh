#!/usr/bin/env sh
# Cross-compiles orch for every supported device from this one machine.
# Only this machine needs Go. Each device needs git, cmake and a C++
# compiler, because orch builds llama.cpp there for its own GPU.
#
#   ./build.sh                 all targets, into dist/
#   ./build.sh linux/arm64     only some targets
#
# Phones (Termux) use linux/arm64: a static Linux binary runs there as is.
set -eu

cd "$(dirname "$0")"
VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
OUT=${OUT:-dist}

if [ $# -gt 0 ]; then
	TARGETS="$*"
else
	TARGETS="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"
fi

mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
for t in $TARGETS; do
	os=${t%/*}
	arch=${t#*/}
	bin="$OUT/orch-$os-$arch"
	[ "$os" = windows ] && bin="$bin.exe"
	echo "building $bin"
	# CGO off: a static binary with no C library to install on the device.
	(cd cmd/orch && CGO_ENABLED=0 GOOS=$os GOARCH=$arch \
		go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$bin" .)
done
echo "done: $OUT/"
