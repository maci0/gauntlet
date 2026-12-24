#!/bin/sh
# Install the latest release binary into ~/.local/bin after verifying its
# SHA-256 checksum against checksums.txt.

(
	set -e
	mkdir -p ~/.local/bin
	cd ~/.local/bin
	release=$(curl -fsSL https://api.github.com/repos/maci0/gauntlet/releases/latest)
	ver=$(printf '%s\n' "$release" | sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')
	if [ -z "$ver" ]; then echo "install failed: could not resolve the latest release" >&2; exit 1; fi
	os=$(uname -s)
	os=$(printf '%s\n' "$os" | tr '[:upper:]' '[:lower:]')
	case "$os" in
	linux|darwin) ;;
	*) echo "install failed: unsupported platform: $os (linux and darwin only)" >&2; exit 1 ;;
	esac
	arch=$(uname -m)
	case "$arch" in
	x86_64) arch=amd64 ;;
	aarch64|arm64) arch=arm64 ;;
	*) echo "install failed: unsupported machine architecture: $arch" >&2; exit 1 ;;
	esac
	asset="gauntlet_${ver}_${os}_${arch}"
	base="https://github.com/maci0/gauntlet/releases/download/v${ver}"
	curl -fsSL "$base/$asset" -o "$asset"
	curl -fsSL "$base/checksums.txt" -o checksums.txt
	awk -v a="$asset" '$2 == a || $2 == "*"a' checksums.txt > asset.sha256
	if [ ! -s asset.sha256 ]; then
		echo "install failed: checksums.txt has no entry for $asset" >&2
		exit 1
	fi
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum -c asset.sha256
	else
		shasum -a 256 -c asset.sha256
	fi
	rm -f asset.sha256 checksums.txt
	mv "$asset" gauntlet
	chmod +x gauntlet
)
