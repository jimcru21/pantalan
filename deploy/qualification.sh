#!/bin/sh
# Evidence for the supported populated v0.x -> v1.0.0 path, not installer smoke.
set -eu

fail() { printf 'qualification: %s\n' "$*" >&2; exit 1; }

assets() (
	tag=$1
	arches=$(sh "$(dirname "$0")/release.sh" architectures "$tag")
	cd "$2"
	set -- install.sh upgrade-path
	for arch in $arches; do
		set -- "$@" "pantalan_${tag}_linux_$arch"
	done
	for file in "$@" SHA256SUMS; do
		if [ ! -f "$file" ] || [ -L "$file" ] || [ ! -s "$file" ]; then
			fail "missing or invalid $tag asset: $file"
		fi
	done
	[ "$(find . -mindepth 1 -maxdepth 1 -printf '%f\n' | LC_ALL=C sort)" = "$(printf '%s\n' "$@" SHA256SUMS | LC_ALL=C sort)" ] ||
		fail "unexpected $tag assets"
	sums=$(sha256sum "$@")
	printf '%s\n' "$sums" | cmp -s SHA256SUMS - || fail "$tag SHA256SUMS does not cover the exact assets"
	{ printf '%s\n' "$sums"; sha256sum SHA256SUMS; } | jq -Rn '[inputs | split("  ") | {(.[1]): .[0]}] | add'
)

required='["reboot","populated-upgrade","dashboard-upgrade","api-upgrade","automatic-upgrade","unsupported-jump","download-failure","interrupted-download","checksum-failure","low-space","interrupted-replacement","failed-migration","dashboard-failure","live-capture-retention","mixed-agents","missing-corrupt-points","interrupted-recovery","delayed-rollback","offline-ssh","retry-suspension","fenced-clean-node","ipv6-firewall"]'
# These variables belong to jq, not the shell.
# shellcheck disable=SC2016
platform_required='def required: $required + (if $distro == "ubuntu-24.04" then ["snap-docker"] else [] end);'

case ${1:-} in
assets)
	[ "$#" -eq 3 ] || fail 'usage: assets TAG DIR'
	assets "$2" "$3"
	;;
record | verify)
	op=$1 source=$2 source_dir=$3 target=$4 target_dir=$5
	shift 5
	case $source in v0.*) ;; *) fail 'a final stable v0.x baseline is required';; esac
	[ "$target" = v1.0.0 ] || fail 'qualification is for v1.0.0'
	source_assets=$(assets "$source" "$source_dir")
	target_assets=$(assets "$target" "$target_dir")
	if [ "$op" = record ]; then
		[ "$#" -eq 3 ] || fail 'usage: record SOURCE SRC_DIR TARGET TARGET_DIR DISTRO ARCH GO_JSON'
		[ "$2" = amd64 ] || fail 'v1.0.0 qualification requires amd64'
		# Only the selected VM test can emit scenario outcomes. No partial run,
		# skip, duplicate result or unstructured log is published as evidence.
		jq -es --arg source "$source" --arg target "$target" --arg distro "$1" --arg arch "$2" \
			--argjson source_assets "$source_assets" --argjson target_assets "$target_assets" --argjson required "$required" "$platform_required"'
			("TestVMReleaseQualification/" + $distro) as $test |
			[.[] | select(.Action == "output" and ((.Test // "") | startswith($test + "/"))) | .Output |
			  capture("qualification-pass: (?<name>[a-z0-9-]+)\\n$").name] as $passed |
			if any(.[]; .Action == "fail" or .Action == "skip") or
			   ([.[] | select(.Action == "pass" and .Test == $test)] | length) != 1 or
			   ([.[] | select(.Action == "pass" and .Test == null)] | length) != 1 or
			   ($passed | sort) != (required | sort)
			then error("missing, skipped or failed qualification scenario")
			else {source:$source,target:$target,source_assets:$source_assets,target_assets:$target_assets,
			      distro:$distro,arch:$arch,substrate:"kvm",scenarios:($passed | map({(.):"pass"}) | add)}
			end' "$3"
	else
		[ "$#" -eq 1 ] || fail 'usage: verify SOURCE SRC_DIR TARGET TARGET_DIR EVIDENCE_DIR'
		for distro in debian-12 debian-13 ubuntu-24.04 ubuntu-26.04; do
			file=$1/$distro-amd64.json
			[ -s "$file" ] || fail "missing evidence: $distro/amd64"
			jq -es --arg source "$source" --arg target "$target" --arg distro "$distro" \
				--argjson source_assets "$source_assets" --argjson target_assets "$target_assets" --argjson required "$required" "$platform_required"'
			length == 1 and (.[0] == {source:$source,target:$target,source_assets:$source_assets,target_assets:$target_assets,
			    distro:$distro,arch:"amd64",substrate:"kvm",scenarios:(required | map({(.):"pass"}) | add)})' \
				"$file" >/dev/null || fail "incomplete or mismatched evidence: $distro/amd64"
		done
		printf 'Qualified %s -> %s on all four amd64 platforms\n' "$source" "$target"
	fi
	;;
*) fail 'expected assets, record or verify' ;;
esac
