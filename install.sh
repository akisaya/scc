#!/bin/sh
#
# scc installer: fetches a release from GitHub and drops the binary on PATH.
#
#   curl -fsSL https://raw.githubusercontent.com/akisaya/scc/main/install.sh | sh
#
# The same file is attached to every release, so once a release is tagged this
# alias works too (it always yields the installer of the current stable tag):
#
#   curl -fsSL https://github.com/akisaya/scc/releases/latest/download/install.sh | sh
#
# Flags are used instead of prompts because stdin is occupied by the pipe:
#
#   -v, --version VERSION   install a specific tag (e.g. v0.8.2); default: latest
#   -d, --dir DIRECTORY     install into DIRECTORY; default: the first of
#                           ~/.local/bin and /usr/local/bin that is already on
#                           PATH and writable, else ~/.local/bin
#       --no-verify         skip the SHA-256 checksum check
#   -h, --help              show this help
#
# Environment: SCC_VERSION, SCC_INSTALL_DIR.
#
# Exit codes: 0 success, 1 install failed, 2 bad usage.

set -eu

REPO="akisaya/scc"
BIN="scc"
MIN_GO_MAJOR=1
MIN_GO_MINOR=24

version=${SCC_VERSION:-}
dir=${SCC_INSTALL_DIR:-}
verify=1

if [ -t 1 ]; then
	bold=$(printf '\033[1m')
	dim=$(printf '\033[2m')
	reset=$(printf '\033[0m')
else
	bold="" dim="" reset=""
fi

step() { printf '%s>%s %s\n' "$bold" "$reset" "$*"; }
note() { printf '%s  %s%s\n' "$dim" "$*" "$reset"; }
warn() { printf 'warning: %s\n' "$*" >&2; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
# A mistake on the command line gets its own exit code, as the header promises.
die_usage() { printf 'error: %s\n' "$*" >&2; exit 2; }

usage() {
	cat <<'EOF'
Install the scc CLI from GitHub Releases.

Usage:
  curl -fsSL https://raw.githubusercontent.com/akisaya/scc/main/install.sh | sh
  curl -fsSL ... | sh -s -- [options]

Options:
  -v, --version VERSION   install a specific tag (e.g. v0.8.2); default: latest
  -d, --dir DIRECTORY     install into DIRECTORY; default: the first of
                          ~/.local/bin and /usr/local/bin that is already on
                          PATH and writable, else ~/.local/bin
      --no-verify         skip the SHA-256 checksum check
  -h, --help              show this help

Environment:
  SCC_VERSION             same as --version
  SCC_INSTALL_DIR         same as --dir

Prebuilt binaries exist for macOS arm64 and Linux amd64. Other Unix targets
(macOS amd64, Linux arm64/armv7) are built from source with Go 1.24+;
Windows users get a .zip from the releases page.
EOF
}

# ---------------------------------------------------------------- arguments

while [ $# -gt 0 ]; do
	case $1 in
	-h | --help)
		usage
		exit 0
		;;
	-v | --version)
		[ $# -ge 2 ] || die_usage "--version needs a value"
		version=$2
		shift 2
		;;
	-v=* | --version=*)
		version=${1#*=}
		shift
		;;
	-d | --dir)
		[ $# -ge 2 ] || die_usage "--dir needs a value"
		dir=$2
		shift 2
		;;
	-d=* | --dir=*)
		dir=${1#*=}
		shift
		;;
	--no-verify)
		verify=0
		shift
		;;
	*)
		die_usage "unknown argument: $1 (try --help)"
		;;
	esac
done

command -v curl >/dev/null 2>&1 || die "curl is required but was not found"

tmp=""
# The EXIT trap must not change the exit status: a usage error exits with 2
# before $tmp is even set, and a failing test here used to turn that into 1.
cleanup() {
	if [ -n "$tmp" ] && [ -d "$tmp" ]; then
		rm -rf "$tmp"
	fi
}
trap cleanup EXIT
# A signal has to end the installer; otherwise it carries on with a temp dir
# that cleanup already removed and reports misleading download errors.
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# ------------------------------------------------------------- platform

os=$(uname -s 2>/dev/null || echo unknown)
case $os in
Darwin) os=darwin ;;
Linux) os=linux ;;
MINGW* | MSYS* | CYGWIN*) os=windows ;;
*) die "unsupported operating system: $os" ;;
esac

if [ "$os" = windows ]; then
	die "this installer targets macOS and Linux; download the .zip from
       https://github.com/$REPO/releases"
fi

machine=$(uname -m 2>/dev/null || echo unknown)
case $machine in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) arch=$machine ;;
esac

# An amd64 shell on Apple silicon (Rosetta) still wants the arm64 build.
if [ "$os" = darwin ] && [ "$arch" = amd64 ]; then
	if [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
		note "running under Rosetta; using the arm64 build"
		arch=arm64
	fi
fi

case "$os-$arch" in
darwin-arm64 | linux-amd64) prebuilt=1 ;;
*) prebuilt=0 ;;
esac

# -------------------------------------------------------------- version

case $version in
"") ;;
v*) ;;
[0-9]*) version="v$version" ;;
*) die_usage "unexpected version: $version (expected something like v0.8.2)" ;;
esac

release_url="https://github.com/$REPO/releases"

if [ -z "$version" ]; then
	step "Resolving the latest release"
	# releases/latest redirects to .../releases/tag/<tag>, which avoids the
	# GitHub API and its rate limits for anonymous callers.
	target=$(curl -fsSLI -o /dev/null -w '%{url_effective}' -L "$release_url/latest" 2>/dev/null || true)
	case $target in
	*/releases/tag/*) version=${target##*/} ;;
	esac

	if [ -z "$version" ]; then
		body=$(curl -fsSL -H 'Accept: application/vnd.github+json' \
			"https://api.github.com/repos/$REPO/releases/latest" 2>/dev/null || true)
		version=$(printf '%s\n' "$body" |
			sed -n 's/^ *"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)
	fi

	[ -n "$version" ] || die "could not determine the latest release; pin one with --version"
	note "$version"
else
	step "Using release $version"
fi

# ---------------------------------------------------------- install target

on_path() {
	case ":$PATH:" in
	*":$1:"*) return 0 ;;
	esac
	return 1
}

# Prefer a directory that is already on PATH: installing into a writable
# /usr/local/bin that the shell never looks at only trades one problem for
# another. A candidate that does not exist yet counts only if it can actually
# be created: macOS puts /usr/local/bin on PATH through /etc/paths even where
# the directory is missing and /usr/local belongs to root.
if [ -z "$dir" ]; then
	for candidate in "$HOME/.local/bin" /usr/local/bin; do
		on_path "$candidate" || continue
		if [ -d "$candidate" ]; then
			[ -w "$candidate" ] || continue
		elif [ -e "$candidate" ] || ! mkdir -p "$candidate" 2>/dev/null; then
			continue
		fi
		dir=$candidate
		break
	done
fi
if [ -z "$dir" ]; then
	if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
		dir=/usr/local/bin
	else
		dir=$HOME/.local/bin
	fi
fi

mkdir -p "$dir" 2>/dev/null || die "cannot create $dir"
# Go rejects a relative GOBIN, and comparing paths below assumes a canonical form.
dir=$(cd "$dir" && pwd) || die "cannot enter $dir"

# --------------------------------------------------------------- download

tmp=$(mktemp -d "${TMPDIR:-/tmp}/scc-install.XXXXXX") || die "cannot create a temp dir"

download() { # url dest
	curl -fsSL --proto '=https' --tlsv1.2 --retry 3 --retry-delay 1 -o "$2" "$1"
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$1" | sed 's/.*= *//'
	else
		return 1
	fi
}

go_ok() {
	command -v go >/dev/null 2>&1 || return 1
	gv=$(go env GOVERSION 2>/dev/null | sed -n 's/^go\([0-9]*\)\.\([0-9]*\).*/\1 \2/p')
	[ -n "$gv" ] || return 1
	major=${gv%% *}
	minor=${gv##* }
	if [ "$major" -gt "$MIN_GO_MAJOR" ]; then return 0; fi
	[ "$major" -eq "$MIN_GO_MAJOR" ] && [ "$minor" -ge "$MIN_GO_MINOR" ]
}

from_source() {
	step "Building from source"
	go_ok || die "no prebuilt binary for $os-$arch and Go $MIN_GO_MAJOR.$MIN_GO_MINOR+ is not installed
       install Go: https://go.dev/dl/ (or pick another machine/arch)"
	note "$(go env GOVERSION)"
	GOBIN=$dir go install "github.com/$REPO@$version" ||
		die "go install failed"
}

if [ "$prebuilt" = 1 ]; then
	asset="$BIN-$os-$arch-$version.tar.gz"
	step "Downloading $asset"
	download "$release_url/download/$version/$asset" "$tmp/$asset" ||
		die "download failed: $release_url/download/$version/$asset"

	# A release always ships checksums.txt, so a check that cannot be completed
	# is a failed check; --no-verify is the explicit way around it.
	if [ "$verify" = 1 ]; then
		download "$release_url/download/$version/checksums.txt" "$tmp/checksums.txt" ||
			die "could not download checksums.txt for $version; use --no-verify to skip the check"
		want=$(awk -v n="$asset" '$2 == n {print $1; exit}' "$tmp/checksums.txt")
		if [ -z "$want" ]; then
			die "$asset is not listed in checksums.txt; use --no-verify to skip the check"
		fi
		got=$(sha256_of "$tmp/$asset") ||
			die "no sha256 tool (sha256sum, shasum or openssl) found; use --no-verify to skip the check"
		if [ "$got" != "$want" ]; then
			die "checksum mismatch for $asset (expected $want, got $got)"
		fi
		note "checksum ok"
	fi

	step "Extracting"
	tar -xzf "$tmp/$asset" -C "$tmp" || die "could not extract $asset"
	[ -f "$tmp/$BIN" ] || die "$asset did not contain $BIN"
else
	note "no prebuilt binary for $os-$arch"
	from_source
	[ -f "$dir/$BIN" ] || die "go install did not produce $dir/$BIN"
fi

# ---------------------------------------------------------------- install

if [ -f "$tmp/$BIN" ]; then
	step "Installing to $dir/$BIN"
	# Write next to the destination first so the final move is atomic: a
	# half-written binary never replaces a working one.
	staged="$dir/.$BIN.$$"
	cp "$tmp/$BIN" "$staged" || die "cannot write to $dir"
	chmod 0755 "$staged"
	mv -f "$staged" "$dir/$BIN" || {
		rm -f "$staged"
		die "cannot replace $dir/$BIN"
	}
fi

if ! on_path "$dir"; then
	printf '\n%s is not on your PATH yet. Add it:\n' "$dir"
	# Suggest a file the login shell actually reads: zsh ignores ~/.profile,
	# and it is the default shell on macOS, where the prebuilt binary lives.
	case "${SHELL:-}" in
	*/zsh)
		printf '  echo '"'"'export PATH="%s:$PATH"'"'"' >> ~/.zprofile\n' "$dir"
		printf '  . ~/.zprofile\n'
		;;
	*/fish)
		printf '  fish_add_path %s\n' "$dir"
		;;
	*)
		printf '  echo '"'"'export PATH="%s:$PATH"'"'"' >> ~/.profile\n' "$dir"
		printf '  . ~/.profile\n'
		;;
	esac
fi

# Look the command up only now: asked before the install, it named an older copy
# even when $dir comes first on PATH and the new binary wins. hash -r drops the
# shell's cached lookup.
hash -r 2>/dev/null || true
active=$(command -v "$BIN" 2>/dev/null || true)
if [ -n "$active" ] && [ "$active" != "$dir/$BIN" ]; then
	warn "another copy takes precedence on PATH: $active"
	note "remove it, or put $dir earlier in PATH"
fi

step "Verifying"
installed=$("$dir/$BIN" --version 2>/dev/null || true)
[ -n "$installed" ] || die "$dir/$BIN does not run on this machine"
note "$installed"

printf '\n%sInstalled %s to %s%s\n' "$bold" "$BIN" "$dir/$BIN" "$reset"
cat <<'EOF'

Next steps:
  scc account add minio -endpoint http://127.0.0.1:9000 \
      -access-key minioadmin -secret-key minioadmin -default-bucket data
  scc ls minio:
  scc web
EOF
