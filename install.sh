#!/bin/sh
# Installs orch for this device from the latest GitHub release:
#
#   curl -fsSL https://raw.githubusercontent.com/coderuhaan2004/orch/main/install.sh | sh
#
#   Termux (Android)             -> orch-android-arm64.deb
#   Debian, Ubuntu (amd64/arm64) -> orch-linux-<arch>.deb
#   macOS, other Linux           -> orch-<os>-<arch> binary
set -eu

REL=https://github.com/coderuhaan2004/orch/releases/latest/download

say() { printf '\033[1m%s\033[0m\n' "$*"; }
sudo_() {
	if [ "$(id -u)" = 0 ]; then "$@"; else sudo "$@"; fi
}
tmp=$(mktemp -d)
chmod 0755 "$tmp" # apt reads local .deb files as its _apt user
trap 'rm -rf "$tmp"' EXIT

# --reinstall: replace an installed orch of the same version too.
# Termux: the .deb, so apt also installs git, cmake, clang, make and python.
case "${PREFIX:-}" in
*com.termux*)
	say "Termux: installing orch-android-arm64.deb"
	curl -fsSL "$REL/orch-android-arm64.deb" -o "$tmp/orch.deb"
	apt update
	apt install -y --reinstall "$tmp/orch.deb"
	say "Installed. Run: orch worker"
	exit 0
	;;
esac

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) echo "unsupported CPU: $(uname -m)" >&2; exit 1 ;;
esac

# Debian, Ubuntu: the .deb, so apt also installs git, cmake, a compiler and python3.
if [ "$os" = linux ] && command -v apt-get >/dev/null 2>&1; then
	say "Debian/Ubuntu: installing orch-linux-$arch.deb"
	curl -fsSL "$REL/orch-linux-$arch.deb" -o "$tmp/orch.deb"
	chmod 0644 "$tmp/orch.deb"
	sudo_ apt-get update
	sudo_ env DEBIAN_FRONTEND=noninteractive apt-get install -y --reinstall "$tmp/orch.deb"
	say "Installed. Run: orch daemon   (host)   or   orch worker   (worker)"
	exit 0
fi

# Anything else: the binary.
case $os in
linux | darwin) ;;
*) echo "unsupported OS: $os (on Windows, see the README)" >&2; exit 1 ;;
esac
dir=${BINDIR:-/usr/local/bin}
say "Installing orch-$os-$arch into $dir"
curl -fsSL "$REL/orch-$os-$arch" -o "$tmp/orch"
chmod 0755 "$tmp/orch"
if [ -w "$dir" ]; then mv "$tmp/orch" "$dir/orch"; else sudo_ mv "$tmp/orch" "$dir/orch"; fi
say "Installed $dir/orch. llama.cpp also needs git, cmake, a C++ compiler and Python 3 (macOS: xcode-select --install && brew install cmake python)."
