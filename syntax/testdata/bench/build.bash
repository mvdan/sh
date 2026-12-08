#!/usr/bin/env bash
#
# Build, test, and package the project for release.
#
# Usage: ./build.bash [-j jobs] [-t target]... [--skip-tests] [--release]

set -euo pipefail
shopt -s nullglob extglob

readonly SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly ROOT="${SCRIPT_DIR%/*}"
readonly DIST="$ROOT/dist"
readonly LOG_DIR="$ROOT/.build-logs"

declare -a TARGETS=()
declare -A BUILD_TIMES=()
declare -i JOBS="$(nproc 2>/dev/null || echo 4)"
SKIP_TESTS=false
RELEASE=false
VERSION=""

log() {
	local level="$1"
	shift
	local ts
	printf -v ts '%(%H:%M:%S)T' -1
	printf '[%s] %-5s %s\n' "$ts" "${level^^}" "$*" >&2
}

fatal() {
	log error "$@"
	exit 1
}

on_exit() {
	local status=$?
	if ((status != 0)); then
		log error "build failed with status $status (line ${BASH_LINENO[0]})"
		if [[ -d $LOG_DIR ]]; then
			local f
			for f in "$LOG_DIR"/*.log; do
				log error "--- tail of ${f##*/} ---"
				tail -n 20 "$f" >&2
			done
		fi
	fi
}
trap on_exit EXIT

usage() {
	sed -n '3,6s/^# \{0,1\}//p' "${BASH_SOURCE[0]}"
}

parse_args() {
	while (($# > 0)); do
		case "$1" in
		-j | --jobs)
			[[ $# -ge 2 ]] || fatal "$1 requires an argument"
			JOBS="$2"
			shift 2
			;;
		-j*)
			JOBS="${1#-j}"
			shift
			;;
		-t | --target)
			TARGETS+=("$2")
			shift 2
			;;
		--target=*)
			TARGETS+=("${1#*=}")
			shift
			;;
		--skip-tests)
			SKIP_TESTS=true
			shift
			;;
		--release)
			RELEASE=true
			shift
			;;
		-h | --help)
			usage
			exit 0
			;;
		--)
			shift
			break
			;;
		-*)
			fatal "unknown flag: $1"
			;;
		*)
			TARGETS+=("$1")
			shift
			;;
		esac
	done

	if ((${#TARGETS[@]} == 0)); then
		TARGETS=(linux/amd64 linux/arm64 darwin/arm64 windows/amd64)
	fi
}

detect_version() {
	if [[ -n ${VERSION_OVERRIDE:-} ]]; then
		VERSION="$VERSION_OVERRIDE"
		return
	fi
	local desc
	if desc="$(git -C "$ROOT" describe --tags --dirty --always 2>/dev/null)"; then
		VERSION="$desc"
	else
		VERSION="0.0.0-dev"
	fi
	if [[ $RELEASE == true && $VERSION =~ -dirty$ ]]; then
		fatal "refusing to build a release from a dirty tree"
	fi
	if [[ $VERSION =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)(-(.*))?$ ]]; then
		log info "version ${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.${BASH_REMATCH[3]}" \
			"${BASH_REMATCH[5]:+(pre-release ${BASH_REMATCH[5]})}"
	fi
}

check_deps() {
	local missing=() dep
	for dep in go git tar zip sha256sum; do
		command -v "$dep" &>/dev/null || missing+=("$dep")
	done
	if ((${#missing[@]})); then
		fatal "missing dependencies: ${missing[*]}"
	fi
	local gover
	gover="$(go env GOVERSION)"
	gover="${gover#go}"
	local IFS=.
	read -r major minor _ <<<"$gover"
	if ((major < 1 || (major == 1 && minor < 22))); then
		fatal "Go 1.22 or later is required, found $gover"
	fi
}

run_tests() {
	if [[ $SKIP_TESTS == true ]]; then
		log warn "skipping tests"
		return
	fi
	log info "running tests"
	local -a pkgs
	mapfile -t pkgs < <(go list ./... | grep -v -e /internal/testdata -e /examples/)
	go vet "${pkgs[@]}"
	local out="$LOG_DIR/test.log"
	if ! go test -race -count=1 "${pkgs[@]}" &>"$out"; then
		grep -E '^(--- FAIL|FAIL|panic:)' "$out" >&2 || true
		fatal "tests failed; see $out"
	fi
	local passed
	passed=$(grep -c '^ok' "$out" || :)
	log info "$passed packages passed"
}

build_target() {
	local target="$1"
	local goos="${target%/*}" goarch="${target#*/}"
	local name="widget-$VERSION-$goos-$goarch"
	local outdir="$DIST/$name"
	local ext=""
	[[ $goos == windows ]] && ext=".exe"

	local start=$SECONDS
	mkdir -p "$outdir"
	local -a ldflags=(
		-s -w
		-X "main.version=$VERSION"
		-X "main.commit=$(git -C "$ROOT" rev-parse --short HEAD)"
		-X "main.date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	)
	CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
		go build -trimpath -ldflags="${ldflags[*]}" \
		-o "$outdir/widget$ext" ./cmd/widget \
		&>"$LOG_DIR/build-$goos-$goarch.log"

	cp "$ROOT"/{README.md,LICENSE} "$outdir/"
	(
		cd "$DIST"
		case $goos in
		windows) zip -qr "$name.zip" "$name" ;;
		*) tar -czf "$name.tar.gz" "$name" ;;
		esac
	)
	rm -rf "$outdir"
	BUILD_TIMES[$target]=$((SECONDS - start))
}

build_all() {
	rm -rf "$DIST"
	mkdir -p "$DIST" "$LOG_DIR"
	local -a pids=()
	local -A pid_target=()
	local target pid running

	for target in "${TARGETS[@]}"; do
		if [[ $target != +([a-z0-9])/+([a-z0-9]) ]]; then
			fatal "invalid target: $target"
		fi
		while running=$(jobs -rp | wc -l) && ((running >= JOBS)); do
			wait -n || fatal "a build job failed"
		done
		log info "building $target"
		build_target "$target" &
		pids+=($!)
		pid_target[$!]=$target
	done

	local failed=0
	for pid in "${pids[@]}"; do
		if ! wait "$pid"; then
			log error "build of ${pid_target[$pid]} failed"
			((failed++)) || true
		fi
	done
	((failed == 0)) || fatal "$failed builds failed"
}

write_checksums() {
	local sums="$DIST/checksums.txt"
	(
		cd "$DIST"
		sha256sum -- *.tar.gz *.zip >"${sums##*/}"
	)
	log info "wrote $(wc -l <"$sums") checksums to ${sums#"$ROOT"/}"
}

summary() {
	local target total=0
	printf '\n%-20s %8s\n' TARGET SECONDS
	printf '%.0s-' {1..29}
	echo
	for target in "${!BUILD_TIMES[@]}"; do
		printf '%-20s %8d\n' "$target" "${BUILD_TIMES[$target]}"
		total=$((total + BUILD_TIMES[$target]))
	done | sort
	printf '%-20s %8d\n' total "$total"

	local size
	for f in "$DIST"/*.@(tar.gz|zip); do
		size=$(stat -c %s "$f")
		printf '%s\t%d KiB\n' "${f##*/}" $((size / 1024))
	done
}

main() {
	parse_args "$@"
	cd "$ROOT"
	check_deps
	detect_version
	log info "building version $VERSION with $JOBS jobs for ${#TARGETS[@]} targets"
	run_tests
	build_all
	write_checksums
	summary
	if [[ $RELEASE == true ]]; then
		cat <<-EOF
			Release artifacts are ready in $DIST.
			Next steps:
			  git push origin "$VERSION"
			  gh release create "$VERSION" $DIST/*
		EOF
	fi
}

main "$@"
