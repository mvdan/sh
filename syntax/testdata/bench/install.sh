#!/bin/sh
# Installer for a command line tool, meant to be run as:
#
#   curl -fsSL https://example.com/install.sh | sh
#
# Environment variables:
#   TOOL_VERSION   version to install, defaults to the latest release
#   TOOL_PREFIX    installation prefix, defaults to $HOME/.local
#   NO_COLOR       disable colored output

set -eu

TOOL_NAME="widget"
BASE_URL="${TOOL_BASE_URL:-https://downloads.example.com/widget}"
PREFIX="${TOOL_PREFIX:-$HOME/.local}"
BIN_DIR="$PREFIX/bin"
VERSION="${TOOL_VERSION:-}"
VERBOSE=0
FORCE=0

if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
	BOLD="$(printf '\033[1m')"
	RED="$(printf '\033[31m')"
	GREEN="$(printf '\033[32m')"
	YELLOW="$(printf '\033[33m')"
	RESET="$(printf '\033[0m')"
else
	BOLD=""
	RED=""
	GREEN=""
	YELLOW=""
	RESET=""
fi

info() {
	printf '%s==>%s %s\n' "$BOLD" "$RESET" "$*"
}

warn() {
	printf '%swarning:%s %s\n' "$YELLOW" "$RESET" "$*" >&2
}

die() {
	printf '%serror:%s %s\n' "$RED" "$RESET" "$*" >&2
	exit 1
}

debug() {
	if [ "$VERBOSE" -eq 1 ]; then
		printf 'debug: %s\n' "$*" >&2
	fi
}

has() {
	command -v "$1" >/dev/null 2>&1
}

usage() {
	cat <<EOF
Usage: install.sh [options]

Options:
  -b DIR     install the binary into DIR (default: $BIN_DIR)
  -v VER     install version VER (default: latest)
  -f         overwrite an existing installation
  -x         print debugging output
  -h         show this help
EOF
}

while getopts "b:v:fxh" opt; do
	case "$opt" in
	b) BIN_DIR="$OPTARG" ;;
	v) VERSION="$OPTARG" ;;
	f) FORCE=1 ;;
	x) VERBOSE=1 ;;
	h)
		usage
		exit 0
		;;
	*)
		usage >&2
		exit 2
		;;
	esac
done
shift $((OPTIND - 1))

if [ $# -gt 0 ]; then
	die "unexpected arguments: $*"
fi

detect_os() {
	os="$(uname -s)"
	case "$os" in
	Linux) echo linux ;;
	Darwin) echo darwin ;;
	FreeBSD) echo freebsd ;;
	MINGW* | MSYS* | CYGWIN*) echo windows ;;
	*) die "unsupported operating system: $os" ;;
	esac
}

detect_arch() {
	arch="$(uname -m)"
	case "$arch" in
	x86_64 | amd64) echo amd64 ;;
	i386 | i686) echo 386 ;;
	aarch64 | arm64) echo arm64 ;;
	armv6* | armv7*) echo arm ;;
	riscv64) echo riscv64 ;;
	*) die "unsupported architecture: $arch" ;;
	esac
}

download() {
	url="$1"
	dest="$2"
	debug "downloading $url to $dest"
	if has curl; then
		curl --proto '=https' --tlsv1.2 -fsSL -o "$dest" "$url"
	elif has wget; then
		wget -q -O "$dest" "$url"
	else
		die "either curl or wget is required"
	fi
}

latest_version() {
	tmp="$1/latest"
	download "$BASE_URL/latest.txt" "$tmp" || die "could not determine the latest version"
	version="$(head -n 1 "$tmp" | tr -d ' \r\n')"
	if [ -z "$version" ]; then
		die "empty version in $BASE_URL/latest.txt"
	fi
	echo "$version"
}

verify_checksum() {
	file="$1"
	sums="$2"
	name="$(basename "$file")"
	expected="$(grep " $name\$" "$sums" | cut -d ' ' -f 1)"
	if [ -z "$expected" ]; then
		die "no checksum found for $name"
	fi
	if has sha256sum; then
		actual="$(sha256sum "$file" | cut -d ' ' -f 1)"
	elif has shasum; then
		actual="$(shasum -a 256 "$file" | cut -d ' ' -f 1)"
	else
		warn "neither sha256sum nor shasum found; skipping verification"
		return 0
	fi
	if [ "$expected" != "$actual" ]; then
		die "checksum mismatch for $name: expected $expected, got $actual"
	fi
	debug "checksum ok for $name"
}

main() {
	os="$(detect_os)"
	arch="$(detect_arch)"

	tmpdir="$(mktemp -d 2>/dev/null || mktemp -d -t "$TOOL_NAME")"
	trap 'rm -rf "$tmpdir"' EXIT INT TERM

	if [ -z "$VERSION" ]; then
		VERSION="$(latest_version "$tmpdir")"
	fi
	VERSION="v${VERSION#v}"

	ext="tar.gz"
	if [ "$os" = windows ]; then
		ext="zip"
	fi
	archive="${TOOL_NAME}_${VERSION}_${os}_${arch}.${ext}"

	if [ -x "$BIN_DIR/$TOOL_NAME" ] && [ "$FORCE" -eq 0 ]; then
		current="$("$BIN_DIR/$TOOL_NAME" --version 2>/dev/null | awk '{print $NF}')"
		if [ "$current" = "$VERSION" ]; then
			info "$TOOL_NAME $VERSION is already installed in $BIN_DIR"
			exit 0
		fi
	fi

	info "installing $TOOL_NAME $VERSION for $os/$arch"
	download "$BASE_URL/$VERSION/$archive" "$tmpdir/$archive"
	download "$BASE_URL/$VERSION/checksums.txt" "$tmpdir/checksums.txt"
	verify_checksum "$tmpdir/$archive" "$tmpdir/checksums.txt"

	case "$ext" in
	tar.gz) tar -xzf "$tmpdir/$archive" -C "$tmpdir" ;;
	zip) unzip -q "$tmpdir/$archive" -d "$tmpdir" ;;
	esac

	bin="$tmpdir/$TOOL_NAME"
	if [ "$os" = windows ]; then
		bin="$bin.exe"
	fi
	[ -f "$bin" ] || die "archive did not contain $TOOL_NAME"

	if [ ! -d "$BIN_DIR" ]; then
		mkdir -p "$BIN_DIR" || die "could not create $BIN_DIR"
	fi
	if [ -w "$BIN_DIR" ]; then
		install -m 0755 "$bin" "$BIN_DIR/"
	elif has sudo; then
		warn "$BIN_DIR is not writable; using sudo"
		sudo install -m 0755 "$bin" "$BIN_DIR/"
	else
		die "$BIN_DIR is not writable"
	fi

	info "${GREEN}installed${RESET} $BIN_DIR/$TOOL_NAME"

	case ":$PATH:" in
	*":$BIN_DIR:"*) ;;
	*)
		warn "$BIN_DIR is not in your PATH"
		echo "Add it by running:"
		echo
		echo "    echo 'export PATH=\"$BIN_DIR:\$PATH\"' >> ~/.profile"
		echo
		;;
	esac
}

main
