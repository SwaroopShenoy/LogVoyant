#!/bin/sh
# Installs the latest LogVoyant release, or $VERSION (for example v0.1.0).
#   curl -fsSL https://raw.githubusercontent.com/SwaroopShenoy/LogVoyant/main/install.sh | sh
set -eu

repo="SwaroopShenoy/LogVoyant"
dir="${INSTALL_DIR:-$HOME/.local/bin}"

fail() { echo "logvoyant install: $*" >&2; exit 1; }

# Everything runs from main so that a cut-off download does nothing.
main() {
    case "$(uname -s)" in
        Linux) os=linux ;;
        Darwin) os=darwin ;;
        *) fail "unsupported system $(uname -s). On Windows use install.ps1." ;;
    esac
    case "$(uname -m)" in
        x86_64 | amd64) arch=amd64 ;;
        aarch64 | arm64) arch=arm64 ;;
        *) fail "unsupported processor $(uname -m)" ;;
    esac

    version="${VERSION:-}"
    if [ -z "$version" ] && [ -z "${BASE_URL:-}" ]; then
        # Resolve "latest" once, so the archive and checksums match.
        url=$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") || fail "cannot reach GitHub"
        version="${url##*/}"
        case "$version" in v*) ;; *) fail "no release found" ;; esac
    fi
    base="${BASE_URL:-https://github.com/$repo/releases/download/$version}"
    name="logvoyant-$os-$arch.tar.gz"

    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    curl -fsSL "$base/$name" -o "$tmp/$name" || fail "cannot download $base/$name"
    curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt" || fail "cannot download checksums"

    want=$(awk -v f="$name" '$2 == f { print $1 }' "$tmp/checksums.txt")
    if command -v sha256sum >/dev/null 2>&1; then
        got=$(sha256sum "$tmp/$name" | awk '{ print $1 }')
    else
        got=$(shasum -a 256 "$tmp/$name" | awk '{ print $1 }')
    fi
    [ -n "$want" ] && [ "$want" = "$got" ] || fail "checksum mismatch for $name"

    tar -xzf "$tmp/$name" -C "$tmp" logvoyant
    mkdir -p "$dir"
    # Replace by rename, which works while the old version is running.
    cp "$tmp/logvoyant" "$dir/.logvoyant.new"
    chmod 755 "$dir/.logvoyant.new"
    mv -f "$dir/.logvoyant.new" "$dir/logvoyant"

    echo "Installed $("$dir/logvoyant" version) to $dir/logvoyant"
    case ":$PATH:" in
        *":$dir:"*) ;;
        *) echo "Add it to your PATH: export PATH=\"$dir:\$PATH\"" ;;
    esac
}

main
