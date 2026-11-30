#!/usr/bin/env sh
# Install lanchat on Linux or macOS:
#   curl -fsSL https://lanchat.devaithal.tech/install.sh | sh
# Set LANCHAT_DIR to choose the install directory (default: ~/.local/bin).
set -eu
repo=Rahul-aithal/lanchat
case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) echo "Unsupported OS $(uname -s). On Windows, use install.ps1." >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "Unsupported CPU $(uname -m)." >&2; exit 1 ;;
esac
dir="${LANCHAT_DIR:-$HOME/.local/bin}"
mkdir -p "$dir"
url="https://github.com/$repo/releases/latest/download/lanchat-$os-$arch"
echo "Downloading $url"
tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
if command -v curl >/dev/null; then curl -fL --progress-bar -o "$tmp" "$url"; else wget -qO "$tmp" "$url"; fi
chmod +x "$tmp"
mv "$tmp" "$dir/lanchat"
[ "$os" = darwin ] && xattr -d com.apple.quarantine "$dir/lanchat" 2>/dev/null || true
echo "Installed $dir/lanchat"
case ":$PATH:" in
  *":$dir:"*) echo "Run: lanchat" ;;
  *) echo "Note: $dir is not on your PATH. Run it as $dir/lanchat, or add it to PATH." ;;
esac
