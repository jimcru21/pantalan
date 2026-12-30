#!/bin/sh
# Builds Pantalan's release assets, the way .github/workflows/release.yml
# publishes them. Run it from a clean checkout of the tag:
#
#   deploy/release.sh check-tag TAG
#   deploy/release.sh architectures TAG
#   deploy/release.sh prepare-policy TAG BASELINE [FROM ...]
#   deploy/release.sh check-policy TAG BASELINE
#   deploy/release.sh build TAG DIR
#
# The assets are the supported Linux binaries, upgrade-path, install.sh
# with the tag and policy baked in, and SHA256SUMS. The binaries embed
# the Dashboard's frontend, which build makes first, so it needs Node and
# npm (web/app/.nvmrc) as well as Go.
set -eu

INSTALLER=deploy/install.sh
POLICY=deploy/upgrade-path

say() {
	printf 'release.sh: %s\n' "$*" >&2
}

die() {
	printf 'release.sh: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat >&2 <<'EOF'
usage: deploy/release.sh check-tag TAG
       deploy/release.sh architectures TAG
       deploy/release.sh prepare-policy TAG BASELINE [FROM ...]
       deploy/release.sh check-policy TAG BASELINE
       deploy/release.sh build TAG DIR
EOF
	exit 2
}

# check_tag TAG: releases are cut only from vX.Y.Z tags, with no
# pre-release or build suffix, so the installer's `sort -V` comparison of
# versions stays correct.
check_tag() {
	# The first arm catches what the second's globs would let through:
	# other characters, a fourth or empty part, or a leading zero.
	case $1 in
	v*[!0-9.]* | v*.*.*.* | v*..* | v*. | v0[0-9]* | v*.0[0-9]*) ;;
	v[0-9]*.[0-9]*.[0-9]*) return 0 ;;
	esac
	die "'$1' is not a release tag: releases are cut only from plain vX.Y.Z tags (no pre-releases)"
}

architectures() {
	case $1 in
	v1.*) printf '%s\n' amd64 ;;
	*) printf '%s\n' 'amd64 arm64' ;;
	esac
}

# The exact same policy goes into the asset read by discovery and the installer.
prepare_policy() {
	pp_tag=$1 pp_baseline=$2
	shift 2
	check_tag "$pp_tag"
	check_tag "$pp_baseline"
	case $pp_baseline in
	v0.*) ;;
	*) die "the designated baseline must be a stable v0.x Release" ;;
	esac
	if [ "$pp_tag" = v1.0.0 ] && { [ "$#" -ne 1 ] || [ "$1" != "$pp_baseline" ]; }; then
		die "v1.0.0 must accept only the designated baseline $pp_baseline"
	fi
	pp_sources=
	for pp_from in "$@"; do
		check_tag "$pp_from"
		if [ "$pp_from" = "$pp_tag" ] ||
			[ "$(printf '%s\n%s\n' "$pp_from" "$pp_tag" | LC_ALL=C sort -V | tail -n 1)" != "$pp_tag" ]; then
			die "$pp_from must be older than $pp_tag"
		fi
		case " $pp_sources " in
		*" $pp_from "*) die "duplicate starting Release $pp_from" ;;
		esac
		pp_sources="$pp_sources $pp_from"
	done
	printf '%s %s%s\n' "$pp_tag" "$pp_baseline" "$pp_sources"
}

read_policy() (
	rp_tag=$1 rp_expected=$2
	[ -r "$POLICY" ] || die "prepare $POLICY for $rp_tag with prepare-policy before tagging"
	set -f
	# Split the stored words as data; compare to the canonical output below.
	# shellcheck disable=SC2046
	set -- $(cat "$POLICY")
	if [ "${1:-}" != "$rp_tag" ] || [ "$#" -lt 2 ]; then
		die "$POLICY must declare $rp_tag and its designated baseline"
	fi
	[ -z "$rp_expected" ] || [ "$2" = "$rp_expected" ] ||
		die "$POLICY must use the maintainer-selected baseline $rp_expected"
	rp_policy=$(prepare_policy "$@")
	printf '%s\n' "$rp_policy" | cmp -s "$POLICY" - || die "$POLICY must match prepare-policy output"
	printf '%s\n' "$rp_policy"
)

# build TAG DIR: the release assets for TAG into DIR, from the checkout this
# script is in. Go stamps the version into the binaries from the tag (no
# ldflags), so the checkout must be clean and at TAG.
build() {
	b_tag=$1
	b_dir=$2
	# The version check runs a binary, so it has to be one this host runs.
	b_os=$(go env GOHOSTOS)
	b_host=$(go env GOHOSTARCH)
	b_arches=$(architectures "$b_tag")
	case "$b_os: $b_arches " in
	linux:*" $b_host "*) ;;
	*) die "build $b_tag on supported Linux hardware ($b_arches): the version check runs the binary" ;;
	esac
	grep -Fxq 'DEFAULT_VERSION=@VERSION@' "$INSTALLER" ||
		die "$INSTALLER must hold the @VERSION@ placeholder"
	grep -Fxq "RELEASE_POLICY='@UPGRADE_PATH@'" "$INSTALLER" ||
		die "$INSTALLER must hold the @UPGRADE_PATH@ placeholder"
	[ -z "$(ls -A "$b_dir")" ] || die "$b_dir isn't empty"
	b_policy=$(read_policy "$b_tag" "")

	# The Dashboard's frontend first, into web/dist, which the binaries
	# embed. npm ci installs exactly the lockfile, and --ignore-scripts
	# keeps any package from running code at install.
	command -v npm >/dev/null || die "npm not found: building the Dashboard's frontend needs Node (web/app/.nvmrc)"
	say "building the Dashboard's frontend"
	(
		cd web/app
		npm ci --ignore-scripts
		npm run build
	) >&2
	[ -f web/dist/index.html ] || die "the frontend build wrote no web/dist/index.html"

	b_assets="install.sh upgrade-path"
	for b_arch in $b_arches; do
		say "building pantalan_${b_tag}_linux_$b_arch"
		CGO_ENABLED=0 GOOS=linux GOARCH=$b_arch \
			go build -trimpath -ldflags="-s -w" -o "$b_dir/pantalan_${b_tag}_linux_$b_arch" ./cmd/pantalan
		b_assets="$b_assets pantalan_${b_tag}_linux_$b_arch"
	done

	b_bin=pantalan_${b_tag}_linux_$b_host
	b_reports=$("$b_dir/$b_bin" version)
	[ "$b_reports" = "$b_tag" ] ||
		die "$b_bin version printed '$b_reports', want $b_tag: build from a clean checkout of the tag"
	say "$b_bin version: $b_reports"

	sed -e "s/@VERSION@/$b_tag/" -e "s/@UPGRADE_PATH@/$b_policy/" "$INSTALLER" >"$b_dir/install.sh"
	printf '%s\n' "$b_policy" >"$b_dir/upgrade-path"

	(
		cd "$b_dir"
		# shellcheck disable=SC2086 # file names without spaces, one per word
		sha256sum $b_assets >SHA256SUMS
		sha256sum -c --strict --quiet SHA256SUMS
	)
	say "wrote the release assets for $b_tag to $b_dir"
}

main() {
	[ $# -ge 1 ] || usage
	cmd=$1
	shift
	case $cmd in
	check-tag)
		[ $# -eq 1 ] || usage
		check_tag "$1"
		;;
	architectures)
		[ $# -eq 1 ] || usage
		check_tag "$1"
		architectures "$1"
		;;
	prepare-policy)
		[ $# -ge 2 ] || usage
		prepare_policy "$@"
		;;
	check-policy)
		[ $# -eq 2 ] || usage
		[ -n "$2" ] || die "set PANTALAN_UPGRADE_BASELINE to the maintainer-selected stable v0.x tag"
		cd "$(dirname "$0")/.."
		read_policy "$1" "$2" >/dev/null
		;;
	build)
		[ $# -eq 2 ] || usage
		check_tag "$1"
		mkdir -p "$2"
		m_dir=$(cd "$2" && pwd)
		cd "$(dirname "$0")/.."
		build "$1" "$m_dir"
		;;
	*) usage ;;
	esac
}

main "$@"
