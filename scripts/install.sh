#!/bin/sh
# Downloads the release binary for this host into bin/herdr-tg and checks
# its SHA-256 against the release checksums file. Run by herdr as the
# plugin's [[build]] step on linux and macos; it gets no HERDR_* variables,
# so everything it needs comes from the checkout and the network.
# HERDR_TG_BASE_URL overrides the download location (used by the install
# verification against a local snapshot); it must be https:// unless
# HERDR_TG_ALLOW_INSECURE_BASE=1. HERDR_TG_EXPECTED_SHA256, set by the
# plugin's own updater, is the checksum the owner approved: the binary must
# match it as well as checksums.txt.
#
# Signed releases also carry release.txt (tag, commit, the checksums lines)
# and release.txt.sig, an SSHSIG by a key in scripts/signing/allowed_signers.
# When ssh-keygen can verify SSHSIG (OpenSSH 8.1+, proven by the self-test
# fixture in scripts/signing/), a bad signature refuses the install. The
# binary is installed and run only when it is bound to something trusted:
# a verified signature or the approved checksum. bin/install-receipt records
# sha256, approved and signature for
# the plugin's updater.
set -eu

cd "$(dirname "$0")/.."

repo=minhkhoale/herdr-telegram-agents

version=$(sed -n 's/^version *= *"\(.*\)"/\1/p' herdr-plugin.toml | head -1)
if [ -z "$version" ]; then
	echo "install: no version in herdr-plugin.toml" >&2
	exit 1
fi

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
darwin | linux) ;;
*)
	echo "install: unsupported os: $os" >&2
	exit 1
	;;
esac

arch=$(uname -m)
case "$arch" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*)
	echo "install: unsupported arch: $arch" >&2
	exit 1
	;;
esac

# Build directly from source in this fork unless HERDR_TG_BASE_URL is explicitly set.
if [ -z "${HERDR_TG_BASE_URL:-}" ] && [ -f go.mod ] && [ -d cmd/herdr-tg ]; then
	go_ver=$(sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' go.mod | head -1)
	go_req=${go_ver:-1.26.12}
	go_bin=""
	if command -v go >/dev/null 2>&1; then
		cur_ver=$(go version 2>/dev/null | sed -n 's/.*go\([0-9][0-9.]*\).*/\1/p')
		# Accept system go only if major.minor >= required major.minor
		req_maj=$(printf '%s' "$go_req" | cut -d. -f1)
		req_min=$(printf '%s' "$go_req" | cut -d. -f2)
		cur_maj=$(printf '%s' "$cur_ver" | cut -d. -f1)
		cur_min=$(printf '%s' "$cur_ver" | cut -d. -f2)
		if [ -n "$cur_maj" ] && [ -n "$cur_min" ] && { [ "$cur_maj" -gt "$req_maj" ] || { [ "$cur_maj" -eq "$req_maj" ] && [ "$cur_min" -ge "$req_min" ]; }; }; then
			go_bin=$(command -v go)
		fi
	fi
	if [ -z "$go_bin" ]; then
		go_dl="1.26.12"
		cache_root="${XDG_CACHE_HOME:-$HOME/.cache}/herdr-tg-go"
		go_dir="${cache_root}/go${go_dl}"
		if [ ! -x "${go_dir}/bin/go" ]; then
			if ! command -v curl >/dev/null 2>&1; then
				echo "install: go >= ${go_req} or curl is required to build from source" >&2
				exit 1
			fi
			echo "install: bootstrapping Go ${go_dl} for ${os}/${arch} into ${go_dir}"
			mkdir -p "$cache_root"
			tgz=$(mktemp "${cache_root}/go.XXXXXX.tar.gz")
			trap 'rm -f "$tgz"' EXIT
			curl --proto =https --proto-redir =https -fsSL --max-time 180 --retry 2 \
				"https://go.dev/dl/go${go_dl}.${os}-${arch}.tar.gz" -o "$tgz"
			rm -rf "$go_dir"
			mkdir -p "$go_dir"
			tar -xzf "$tgz" --strip-components=1 -C "$go_dir"
			rm -f "$tgz"
			trap - EXIT
		fi
		go_bin="${go_dir}/bin/go"
	fi

	echo "install: building herdr-tg ${version} from source (${os}/${arch}) with $("$go_bin" version)"
	mkdir -p bin
	tmp=$(mktemp bin/herdr-tg.XXXXXX)
	trap 'rm -f "$tmp"' EXIT
	cache_root="${XDG_CACHE_HOME:-$HOME/.cache}/herdr-tg-go"
	mkdir -p "${cache_root}/gopath" "${cache_root}/gocache"
	# Isolate from stale/read-only system GOROOT, GOPATH, or GOPROXY env vars.
	unset GOROOT
	export GOPATH="${cache_root}/gopath"
	export GOMODCACHE="${cache_root}/gopath/pkg/mod"
	export GOCACHE="${cache_root}/gocache"
	export GOPROXY="https://proxy.golang.org,direct"
	"$go_bin" build -o "$tmp" ./cmd/herdr-tg
	if command -v sha256sum >/dev/null 2>&1; then
		actual=$(sha256sum "$tmp" | cut -d' ' -f1)
	else
		actual=$(shasum -a 256 "$tmp" | cut -d' ' -f1)
	fi
	mv "$tmp" bin/herdr-tg
	chmod 0755 bin/herdr-tg
	printf 'sha256 %s\napproved none\nsignature source-build\n' "$actual" >bin/install-receipt
	trap - EXIT
	echo "install: built bin/herdr-tg from source"
	./bin/herdr-tg version
	exit 0
fi

if ! command -v curl >/dev/null 2>&1; then
	echo "install: curl is required" >&2
	exit 1
fi

asset="herdr-tg_${os}_${arch}"
base=${HERDR_TG_BASE_URL:-https://github.com/${repo}/releases/download/v${version}}
# Only https, also across redirects, unless a local snapshot opts out.
secure="--proto =https --proto-redir =https"
case "$base" in
https://*) ;;
*)
	if [ "${HERDR_TG_ALLOW_INSECURE_BASE:-}" != "1" ]; then
		echo "install: HERDR_TG_BASE_URL must be https:// (set HERDR_TG_ALLOW_INSECURE_BASE=1 for a local snapshot)" >&2
		exit 1
	fi
	secure=""
	;;
esac
echo "install: herdr-tg ${version} for ${os}/${arch}"

mkdir -p bin
tmp=$(mktemp bin/herdr-tg.XXXXXX)
sums=$(mktemp bin/checksums.XXXXXX)
stmt=$(mktemp bin/release.XXXXXX)
sig=$(mktemp bin/release-sig.XXXXXX)
receipt=$(mktemp bin/receipt.XXXXXX)
trap 'rm -f "$tmp" "$sums" "$stmt" "$sig" "$receipt"' EXIT

# fetch_optional URL OUT succeeds when the file was downloaded and fails when
# the release has no such asset (HTTP 404); any other failure ends the script.
fetch_optional() {
	# shellcheck disable=SC2086
	code=$(curl $secure -sSL --max-time 60 --retry 2 -o "$2" -w '%{http_code}' "$1") || code=failed
	case "$code" in
	200) return 0 ;;
	404) return 1 ;;
	esac
	echo "install: downloading $(basename "$1") failed (${code})" >&2
	exit 1
}

# can_verify succeeds when this ssh-keygen verifies the bundled self-test
# signature, so a later failure means a bad signature, not an old tool.
can_verify() {
	command -v ssh-keygen >/dev/null 2>&1 || return 1
	ssh-keygen -Y verify -f scripts/signing/selftest_signers -I herdr-tg-selftest \
		-n herdr-tg-selftest -s scripts/signing/selftest.txt.sig \
		<scripts/signing/selftest.txt >/dev/null 2>&1
}

echo "install: downloading ${asset}"
# shellcheck disable=SC2086 # $secure is a deliberate word list
curl $secure -fsSL --max-time 120 --retry 2 "${base}/${asset}" -o "$tmp"
# shellcheck disable=SC2086
curl $secure -fsSL --max-time 60 --retry 2 "${base}/checksums.txt" -o "$sums"

lines=$(grep -c " \{1,\}${asset}\$" "$sums" || true)
if [ "$lines" = "0" ]; then
	echo "install: ${asset} is missing from checksums.txt" >&2
	exit 1
fi
if [ "$lines" != "1" ]; then
	echo "install: ${asset} is listed ${lines} times in checksums.txt" >&2
	exit 1
fi
expected=$(grep " \{1,\}${asset}\$" "$sums" | cut -d' ' -f1)
if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$tmp" | cut -d' ' -f1)
else
	actual=$(shasum -a 256 "$tmp" | cut -d' ' -f1)
fi
if [ "$expected" != "$actual" ]; then
	echo "install: checksum mismatch for ${asset}" >&2
	echo "install: expected ${expected}, got ${actual}" >&2
	exit 1
fi
approved=$(printf '%s' "${HERDR_TG_EXPECTED_SHA256:-}" | tr '[:upper:]' '[:lower:]')
if [ -n "$approved" ] && [ "$approved" != "$actual" ]; then
	echo "install: ${asset} differs from the approved checksum" >&2
	echo "install: approved ${approved}, got ${actual}" >&2
	exit 1
fi
echo "install: checksum ok"

signature=absent
if fetch_optional "${base}/release.txt" "$stmt" && fetch_optional "${base}/release.txt.sig" "$sig"; then
	if can_verify; then
		if ! ssh-keygen -Y verify -f scripts/signing/allowed_signers -I herdr-tg-release \
			-n herdr-tg-release -s "$sig" <"$stmt" >/dev/null 2>&1; then
			echo "install: release signature does not verify" >&2
			exit 1
		fi
		if [ "$(head -n 1 "$stmt")" != "tag v${version}" ]; then
			echo "install: the signed statement is not for v${version}" >&2
			exit 1
		fi
		if [ "$(grep -c " \{1,\}${asset}\$" "$stmt" || true)" != "1" ]; then
			echo "install: the signed statement does not list ${asset} exactly once" >&2
			exit 1
		fi
		signed=$(grep " \{1,\}${asset}\$" "$stmt" | cut -d' ' -f1)
		if [ "$signed" != "$expected" ]; then
			echo "install: the signed checksum for ${asset} differs from checksums.txt" >&2
			exit 1
		fi
		signature=verified
		echo "install: release signature ok"
	else
		signature=unverifiable
		echo "install: cannot check the release signature (needs OpenSSH 8.1 or newer)" >&2
	fi
else
	echo "install: release v${version} is not signed" >&2
fi

if [ "$signature" != verified ] && [ -z "$approved" ]; then
	echo "install: [FIX] installation requires a verified signature or an approved checksum" >&2
	exit 1
fi
echo "install: [FIX] release trust verified (signature=${signature}, approved=${approved:+present})"

printf 'sha256 %s\napproved %s\nsignature %s\n' "$actual" "${approved:-none}" "$signature" >"$receipt"
mv "$tmp" bin/herdr-tg
chmod 0755 bin/herdr-tg
mv "$receipt" bin/install-receipt
rm -f "$sums" "$stmt" "$sig"
trap - EXIT

echo "install: installed bin/herdr-tg"
./bin/herdr-tg version
