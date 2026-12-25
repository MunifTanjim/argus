#!/usr/bin/env bash
# Builds libghostty-vt with Zig and prints the cgo environment that links it.
#
#   scripts/libghostty.sh host            print the Zig target of this machine
#   scripts/libghostty.sh build [TARGET]  build libghostty-vt, print its prefix
#   scripts/libghostty.sh env [TARGET]    build, then print shell exports for go
#
# TARGET is one of aarch64-macos, x86_64-macos, aarch64-linux-musl,
# x86_64-linux-musl. It defaults to the host. Each build is cached in
# .cache/ghostty/<commit>/<target>.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck source=libghostty.env
. "$root/scripts/libghostty.env"
cache="$root/.cache/ghostty/$GHOSTTY_COMMIT"

die() {
	echo "libghostty: $*" >&2
	exit 1
}

host_target() {
	local arch os
	case "$(uname -m)" in
	arm64 | aarch64) arch=aarch64 ;;
	x86_64 | amd64) arch=x86_64 ;;
	*) die "unsupported architecture $(uname -m)" ;;
	esac
	case "$(uname -s)" in
	Darwin) os=macos ;;
	Linux) os=linux-musl ;;
	*) die "unsupported OS $(uname -s)" ;;
	esac
	echo "$arch-$os"
}

check_target() {
	case "$1" in
	aarch64-macos | x86_64-macos | aarch64-linux-musl | x86_64-linux-musl) ;;
	*) die "unsupported target $1" ;;
	esac
}

check_zig() {
	command -v zig >/dev/null || die "zig $ZIG_VERSION is required: https://ziglang.org/download/"
	local have
	have=$(zig version)
	[ "$have" = "$ZIG_VERSION" ] || die "zig $ZIG_VERSION is required, found $have"
}

# Prints the install prefix. Progress goes to stderr, so `env` output stays clean.
build() {
	local target=$1 prefix="$cache/$1"
	check_target "$target"
	if [ -f "$prefix/lib/libghostty-vt.a" ]; then
		echo "$prefix"
		return
	fi
	check_zig
	if [ ! -d "$cache/src/.git" ]; then
		echo "libghostty: fetching ghostty $GHOSTTY_COMMIT" >&2
		mkdir -p "$cache/src"
		git -C "$cache/src" init -q
		git -C "$cache/src" remote add origin "$GHOSTTY_REPO"
		git -C "$cache/src" fetch -q --depth 1 origin "$GHOSTTY_COMMIT"
		git -C "$cache/src" checkout -q FETCH_HEAD
	fi
	echo "libghostty: building libghostty-vt for $target" >&2
	# On macOS, zig build calls libtool -static, which only Apple's libtool
	# takes. GNU libtool from Homebrew can come first on PATH.
	(cd "$cache/src" && PATH="/usr/bin:$PATH" zig build -Demit-lib-vt -Doptimize=ReleaseFast \
		-Dtarget="$target" --prefix "$prefix" >&2)
	echo "$prefix"
}

env_for() {
	local target=$1 prefix goos goarch cc
	# The Go binding finds libghostty-vt with pkg-config.
	command -v pkg-config >/dev/null || die "pkg-config is required"
	prefix=$(build "$target")
	case "$target" in
	aarch64-*) goarch=arm64 ;;
	x86_64-*) goarch=amd64 ;;
	esac
	case "$target" in
	*-macos)
		goos=darwin
		local sdk
		sdk=$(xcrun --show-sdk-path 2>/dev/null) || die "macOS targets need the macOS SDK (xcode-select --install)"
		if [ "$target" = "$(host_target)" ]; then
			# Apple clang for the host: the race detector passes -Wl,-U,
			# which Zig's macOS linker does not take.
			cc=clang
		else
			# The Go runtime links -lresolv, and Zig has no macOS SDK. The
			# -L and -F paths are relative to the sysroot.
			cc="zig cc -target $target --sysroot $sdk -L/usr/lib -F/System/Library/Frameworks"
		fi
		;;
	*-linux-musl)
		goos=linux
		cc="zig cc -target $target"
		;;
	esac
	echo "export CGO_ENABLED=1"
	echo "export GOOS=$goos"
	echo "export GOARCH=$goarch"
	echo "export CC='$cc'"
	echo "export PKG_CONFIG_PATH='$prefix/lib/pkgconfig'"
	if [ "$goos" = linux ]; then
		# Static musl binaries, with DNS and user lookups in pure Go as in
		# the CGO_ENABLED=0 builds.
		echo "export GOFLAGS='-tags=netgo,osusergo'"
		echo "export CGO_LDFLAGS='-static'"
	fi
}

cmd=${1:-}
[ $# -gt 0 ] && shift
case "$cmd" in
host) host_target ;;
build) build "${1:-$(host_target)}" ;;
env) env_for "${1:-$(host_target)}" ;;
*) die "usage: $0 host | build [TARGET] | env [TARGET]" ;;
esac
