#!/usr/bin/env bash
# Splits the Go tests into shards, one CI job each (.github/workflows/ci.yml),
# so the test step is not as long as its slowest package run serially.
#
#   scripts/test-shard.sh matrix         the shard jobs, as JSON for CI's matrix
#   scripts/test-shard.sh run PKG I N    shard I of N of PKG's tests, with -race
#   scripts/test-shard.sh run rest       every package not in SPLIT, whole, with -race
#   scripts/test-shard.sh verify         the guard: fails unless each SPLIT package's
#                                        shards run each of its tests exactly once,
#                                        and rest is every other package
#
# A shard is every Nth name of the package's sorted top-level tests, as
# `go test -list` gives them, so a new test lands in a shard by itself. Each
# shard is its own `go test` run, so its package's TestMain (and the checks
# it makes after m.Run) runs once per shard.
set -euo pipefail

# The packages split into shards, and into how many. Every other package runs
# whole in the "rest" job. Change a count here; the matrix follows.
SPLIT=(
	./internal/workflow:3
	./internal/itemservice:2
	./internal/check:2
)

# list_tests prints PKG's top-level tests, sorted: the names `go test` runs
# (benchmarks it does not, so they are left out). -race makes it the same
# build the shard runs. Listing runs TestMain, so its log is dropped.
list_tests() {
	local out
	out=$(go test -race -list '.*' "$1" 2>/dev/null) || {
		echo "go test -list $1 failed:" >&2
		go test -race -list '.*' "$1" >&2 || true
		return 1
	}
	grep -E '^(Test|Fuzz|Example)[A-Za-z0-9_]*$' <<<"$out" | sort || true
}

# shard_of I N prints the names on stdin that fall in shard I of N.
shard_of() {
	awk -v i="$1" -v n="$2" '(NR - 1) % n == i - 1'
}

# regex_of prints the -run pattern for the names on stdin: only those, whole.
regex_of() {
	echo "^($(paste -sd'|'))\$"
}

# split_paths prints the import paths of the SPLIT packages.
split_paths() {
	local e
	for e in "${SPLIT[@]}"; do
		go list "${e%%:*}"
	done
}

rest_packages() {
	go list ./... | grep -vxF -f <(split_paths)
}

matrix() {
	local e pkg n i sep=""
	printf '['
	for e in "${SPLIT[@]}"; do
		pkg=${e%%:*} n=${e##*:}
		for ((i = 1; i <= n; i++)); do
			printf '%s{"name":"%s %d/%d","pkg":"%s","i":%d,"n":%d}' "$sep" "${pkg##*/}" "$i" "$n" "$pkg" "$i" "$n"
			sep=,
		done
	done
	printf '%s{"name":"rest","pkg":"rest","i":0,"n":0}]\n' "$sep"
}

run() {
	if [[ $1 == rest ]]; then
		# shellcheck disable=SC2046 # one argument per package
		go test -race -count=1 $(rest_packages)
		return
	fi
	local pkg=$1 i=$2 n=$3 names
	names=$(list_tests "$pkg" | shard_of "$i" "$n")
	if [[ -z $names ]]; then
		echo "$pkg shard $i/$n: no tests"
		return
	fi
	echo "$pkg shard $i/$n: $(wc -l <<<"$names") tests"
	go test -race -count=1 -run "$(regex_of <<<"$names")" "$pkg"
}

verify() {
	local failed=0 e pkg n i all union names re matched all_pkgs
	all_pkgs=$(go list ./...)
	for e in "${SPLIT[@]}"; do
		pkg=${e%%:*} n=${e##*:}
		if ! grep -qxF -- "$(go list "$pkg" 2>/dev/null)" <<<"$all_pkgs"; then
			echo "FAIL: $pkg (in SPLIT) is not a package of this module" >&2
			failed=1
			continue
		fi
		all=$(list_tests "$pkg")
		if [[ -z $all ]]; then
			echo "FAIL: $pkg lists no tests" >&2
			failed=1
			continue
		fi
		union=""
		for ((i = 1; i <= n; i++)); do
			names=$(shard_of "$i" "$n" <<<"$all")
			union+=$names$'\n'
			# The -run pattern must pick exactly this shard's names out of
			# the package's tests.
			re=$(regex_of <<<"$names")
			matched=$(grep -E -- "$re" <<<"$all" || true)
			if [[ $matched != "$names" ]]; then
				echo "FAIL: $pkg shard $i/$n: its -run pattern picks other tests than its own" >&2
				failed=1
			fi
		done
		union=$(grep -v '^$' <<<"$union" | sort)
		if [[ $union != "$all" ]]; then
			echo "FAIL: $pkg: its $n shards do not run each test exactly once (< missing, > extra or twice):" >&2
			diff <(echo "$all") <(echo "$union") >&2 || true
			failed=1
		else
			echo "ok: $pkg: $(wc -l <<<"$all") tests in $n shards, each exactly once"
		fi
	done
	# Every package is in SPLIT once or in rest.
	if [[ $(split_paths | sort | uniq -d) ]]; then
		echo "FAIL: SPLIT names a package twice" >&2
		failed=1
	fi
	if [[ $( (split_paths; rest_packages) | sort) != "$(sort <<<"$all_pkgs")" ]]; then
		echo "FAIL: the shards and rest are not every package of the module, once each" >&2
		failed=1
	else
		echo "ok: rest runs the other $(rest_packages | wc -l) packages"
	fi
	return "$failed"
}

case ${1:-} in
matrix) matrix ;;
run)
	shift
	run "$@"
	;;
verify) verify ;;
*)
	echo "usage: $0 matrix | run PKG I N | run rest | verify" >&2
	exit 2
	;;
esac
