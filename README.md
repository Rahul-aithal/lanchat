# lanchat

Serverless terminal chat for everyone on the same Wi-Fi / hotspot. Share code
snippets, files and tokens. One static binary, no install, works on Windows,
Linux and macOS.

- **Zero config**: peers find each other automatically via UDP broadcast.
- **No server**: every peer connects directly to every other peer (full mesh), and
  anyone can leave without breaking the chat.
- **Encrypted rooms**: `--room <password>` encrypts everything (AES-256-GCM, scrypt
  key). Only people with the same password can see or join the chat.
- **Code friendly**: ``` fenced blocks are syntax highlighted, `/send` shares a
  file, `/copy` copies a snippet or token to your clipboard, and `/save` writes one to disk.

## Install

**Easiest:** go to **https://lanchat.devaithal.tech** (or the [latest release](https://github.com/Rahul-aithal/lanchat/releases/latest)),
download the file for your computer, and double-click it (or run it from a terminal):

| Computer | File |
|---|---|
| Windows | `lanchat-windows-amd64.exe` |
| Mac (Apple Silicon M1/M2/M3…) | `lanchat-darwin-arm64` |
| Mac (Intel) | `lanchat-darwin-amd64` |
| Linux | `lanchat-linux-amd64` (`-arm64` for Raspberry Pi and other ARM boards) |

**One-line install** (puts `lanchat` on your PATH):

```sh
# Linux / macOS
curl -fsSL https://lanchat.devaithal.tech/install.sh | sh
```

```powershell
# Windows (PowerShell)
irm https://lanchat.devaithal.tech/install.ps1 | iex
```

**With Go:** `go install github.com/Rahul-aithal/lanchat@latest`

## Run

Just run `lanchat`. It asks for your name and a room password. Everyone who types the
same password ends up in the same encrypted room. Press Enter for the public room.

You can skip the questions with flags:

```sh
lanchat --room our-secret --nick alice
lanchat --room ""                       # public room, no prompt
```

Flags: `--nick name`, `--room pw` (or env `LANCHAT_ROOM`), `--port 7531`, `--connect ip:port`, `--version`,
`--update`, `--no-update-check`.

## Updating

lanchat checks for a new version when it starts (quietly skipped when there's no internet) and
shows a notice in the chat. To update, quit and run:

```sh
lanchat --update
```

It downloads the build for your system, verifies it against the release checksums, and replaces
itself. If lanchat is installed in a system folder, run it with `sudo` (or as administrator on
Windows). Re-running the install command also updates it.

**macOS (manual download):** the binary is unsigned, so the first time run
`chmod +x ./lanchat-darwin-* && xattr -d com.apple.quarantine ./lanchat-darwin-*`
(the install script does this for you).
**Windows:** allow lanchat when the firewall prompt appears, and tick **Private networks**.
If you join a network Windows has marked *Public*, tick that box too, or set the network to Private.

## Keys & commands

| Key | Action |
|---|---|
| Enter | send |
| Ctrl+J / Alt+Enter | new line |
| Ctrl+V | paste from the system clipboard (terminal paste works too) |
| ↑ / ↓ | bring back earlier messages to edit or resend |
| PgUp/PgDn, Shift+↑/↓ | scroll |
| Esc | clear input |
| Ctrl+C | quit |

| Command | |
|---|---|
| `/send <file>` | share a text file (≤ 1 MB) |
| `/copy [n] [all]` | copy message `#n` (default: latest from someone else). Copies only the code blocks unless you add `all` |
| `/save [n] [path]` | save message / shared file to disk (never overwrites an existing file) |
| `/expand [n]` | show a long code block in full |
| `/stats` | show CPU, memory and network usage (also shown live in the sidebar) |
| `/nick <name>`, `/peers`, `/connect <ip[:port]>`, `/clear`, `/quit` | |

Start a message with `//` to send a literal `/`.

## Troubleshooting

- **Nobody shows up**: first check that everyone is in the same room (the header shows *public*
  or *private #tag*); lanchat tells you when it sees someone in a different room. Next, the
  firewall: on Windows, a Wi-Fi marked *Public* blocks lanchat unless you allowed it for public
  networks (lanchat prints the exact fix after 15 seconds alone). Networks that drop broadcasts
  are handled automatically: while alone, lanchat also checks every address on your subnet
  directly. Some hotspots and guest networks enable *client isolation*, which blocks devices
  from talking to each other, and nothing can work around that. Otherwise use
  `/connect <their ip:port>` (each person's address is shown at startup). Connecting to one
  person is enough, because peers share their peer lists.
- **Copy doesn't work on Linux**: install `wl-clipboard` (Wayland) or `xclip`. Otherwise lanchat
  falls back to OSC 52, which most modern terminals support.

## Build

Requires Go (see `go.mod` for the version).

```sh
go test ./...
./build.sh            # → dist/lanchat-{linux,darwin,windows}-{amd64,arm64} + checksums.txt
```

To publish a release, push a tag: `git tag v1.0.0 && git push origin v1.0.0`. GitHub Actions
tests, builds every platform, and attaches the binaries to a new release.

The demo video on the site is a scripted recording of the real app. After changing the UI,
re-record it with `scripts/demo/record.sh` (needs Python 3 with Pillow, ffmpeg and the
JetBrains Mono Nerd Font); it updates `site/demo.mp4` and `site/demo-poster.png`.

## How it works

Each instance listens on TCP (default 7531) and broadcasts a beacon every 2 s on UDP 7531 to
every interface's broadcast address. A beacon contains a random node id, the TCP port and a room
tag, which is a hash of the room key. When two peers see each other, the one with the lower id
dials the other (with a fallback if broadcast only works in one direction). They exchange
encrypted hellos, and a wrong password fails decryption, so the connection is dropped. Peers
gossip their peer lists every 10 s, which keeps the mesh complete and doubles as a keepalive.
Duplicate connections are resolved the same way on both sides. All remote text is stripped of
terminal escape sequences before display.

Not stored anywhere: chat history lives only in memory, and late joiners don't see earlier messages.
