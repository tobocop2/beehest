#!/bin/sh
# beehest installer for macOS and Linux: picks the archive for this machine,
# checks it against the release's checksums.txt, and installs one file.
#   curl -fsSL https://tobocop2.github.io/beehest/install.sh | sh
# Settings: BEEHEST_VERSION, BEEHEST_INSTALL_DIR, BEEHEST_NO_MODIFY_PATH, BEEHEST_DOWNLOAD_BASE.
set -eu

REPO="tobocop2/beehest"
RELEASES_URL="https://github.com/${REPO}/releases"

work=""
partial=""

say() { printf 'beehest: %s\n' "$*"; }
die() { printf 'beehest: error: %s\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }
fetch() { curl -fsSL --retry 3 -o "$2" "$1"; }

cleanup() {
  [ -z "${partial}" ] || rm -f "${partial}"
  [ -z "${work}" ] || rm -rf "${work}"
}

# The tag of the newest release: the latest stable one, else the newest of all.
latest_tag() {
  lt_url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "${RELEASES_URL}/latest" 2>/dev/null || true)
  case "${lt_url}" in
    */releases/tag/*) echo "${lt_url##*/}"; return 0 ;;
  esac
  curl -fsSL "https://api.github.com/repos/${REPO}/releases?per_page=1" \
    | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1
}

sha256_of() {
  if have sha256sum; then sha256sum "$1" | awk '{print $1}'
  elif have shasum; then shasum -a 256 "$1" | awk '{print $1}'
  else die "Neither sha256sum nor shasum is installed, so the archive cannot be checked."
  fi
}

# Adds the install folder to the PATH of the login shell, once.
add_to_path() {
  case ":${PATH}:" in *":$1:"*) return 0 ;; esac
  [ "${BEEHEST_NO_MODIFY_PATH:-}" != 1 ] || { say "$1 is not on your PATH."; return 0; }
  case "${SHELL:-}" in
    */zsh) ap_profile="${ZDOTDIR:-${HOME}}/.zshrc" ;;
    */fish) say "run: fish_add_path $1"; return 0 ;;
    */bash) ap_profile="${HOME}/.bashrc"; [ "${os}" != darwin ] || ap_profile="${HOME}/.bash_profile" ;;
    *) ap_profile="${HOME}/.profile" ;;
  esac
  ap_line="export PATH=\"$1:\$PATH\""
  if [ -f "${ap_profile}" ] && grep -qxF "${ap_line}" "${ap_profile}"; then return 0; fi
  printf '\n# beehest\n%s\n' "${ap_line}" >> "${ap_profile}"
  say "added $1 to PATH in ${ap_profile}. Open a new shell to use it."
}

have curl || die "curl is required."
case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) die "Unsupported platform $(uname -s). beehest ships for macOS and Linux: ${RELEASES_URL}" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) die "Unsupported architecture $(uname -m). beehest ships for amd64 and arm64: ${RELEASES_URL}" ;;
esac

[ -n "${HOME:-}" ] || die "HOME is not set."
dir="${BEEHEST_INSTALL_DIR:-${HOME}/.local/bin}"
case "${dir}" in
  /*) ;;
  *) die "BEEHEST_INSTALL_DIR must be an absolute path, not ${dir}." ;;
esac
case "${dir}" in
  *[\"\$\`\\]*) die "BEEHEST_INSTALL_DIR must not hold a quote, dollar sign, backtick or backslash." ;;
esac
[ ! -d "${dir}/beehest" ] || die "${dir}/beehest is a folder. Remove it or set BEEHEST_INSTALL_DIR."

version="${BEEHEST_VERSION:-}"
version="${version#v}"
base="${BEEHEST_DOWNLOAD_BASE:-}"
if [ -z "${base}" ]; then
  [ -n "${version}" ] || { tag=$(latest_tag); version="${tag#v}"; }
  [ -n "${version}" ] || die "Cannot find the latest release. Set BEEHEST_VERSION."
  base="${RELEASES_URL}/download/v${version}"
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/beehest.XXXXXX")
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

fetch "${base}/checksums.txt" "${work}/checksums.txt" || die "Cannot download ${base}/checksums.txt."
# One line of checksums.txt: "<sha256>  beehest_<version>_<os>_<arch>.tar.gz".
entry=$(awk -v v="${version}" -v os="${os}" -v arch="${arch}" '
  { gsub(/\r/, ""); n = "_" os "_" arch ".tar.gz" }
  v != "" && $2 == "beehest_" v n { print; exit }
  v == "" && $2 ~ /^beehest_/ && substr($2, length($2) - length(n) + 1) == n { print; exit }
' "${work}/checksums.txt")
[ -n "${entry}" ] || die "No beehest ${version:+${version} }archive for ${os}/${arch} in ${base}/checksums.txt."
archive=${entry##* }
want=${entry%% *}

say "downloading ${archive}"
fetch "${base}/${archive}" "${work}/${archive}" || die "Cannot download ${base}/${archive}."
got=$(sha256_of "${work}/${archive}")
[ "${got}" = "${want}" ] || die "Checksum mismatch for ${archive}: expected ${want}, got ${got}. Nothing was installed."

mkdir "${work}/unpacked"
tar -xzf "${work}/${archive}" -C "${work}/unpacked" beehest || die "The archive holds no beehest binary."

mkdir -p "${dir}"
partial="${dir}/.beehest.$$"
cp "${work}/unpacked/beehest" "${partial}"
chmod 755 "${partial}"
mv -f "${partial}" "${dir}/beehest"
partial=""
say "installed ${dir}/beehest"
add_to_path "${dir}"
