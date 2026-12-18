#!/bin/sh
# Re-records the site demo video (site/demo.mp4 and site/demo-poster.png).
# Needs Python 3 with Pillow, ffmpeg with libx264, and the JetBrains Mono
# Nerd Font in ~/.local/share/fonts.
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

version=$(git -C "$root" describe --tags --abbrev=0 2>/dev/null || echo dev)
(cd "$root" && go build -ldflags "-X main.version=$version" -o "$work/lanchat" . && go build -o "$work/demobot" ./scripts/demo/bot)

# /copy must not touch the real clipboard.
mkdir "$work/shim"
for c in xclip xsel wl-copy; do
  printf '#!/bin/sh\ncat >/dev/null\n' > "$work/shim/$c"
  chmod +x "$work/shim/$c"
done

python3 "$root/scripts/demo/record.py" "$work/out" "$work"
cp "$work/out/demo.mp4" "$work/out/demo-poster.png" "$root/site/"
echo "updated site/demo.mp4 and site/demo-poster.png"
