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

## Run

Download the binary for your OS from `dist/` (or build, see below) and run:

```sh
./lanchat-linux-amd64 --room our-secret          # Linux
./lanchat-darwin-arm64 --room our-secret         # Apple Silicon Mac (darwin-amd64 for Intel)
lanchat-windows-amd64.exe --room our-secret      # Windows (Windows Terminal recommended)
```

Everyone must use the same `--room` password (or none at all for the public room).
Flags: `--nick name`, `--room pw` (or env `LANCHAT_ROOM`), `--port 7531`, `--connect ip:port`.

**macOS:** the first time, run `xattr -d com.apple.quarantine ./lanchat-darwin-*` (the
binary is unsigned), and `chmod +x` it.
**Windows:** allow lanchat when the firewall prompt appears, and tick **Private networks**.
If you join a network Windows has marked *Public*, tick that box too, or set the network to Private.

## Keys & commands

| Key | Action |
|---|---|
| Enter | send |
| Ctrl+J / Alt+Enter | new line |
| Ctrl+V | paste from the system clipboard (terminal paste works too) |
| PgUp/PgDn, Shift+↑/↓ | scroll |
| Esc | clear input |
| Ctrl+C | quit |

| Command | |
|---|---|
| `/send <file>` | share a text file (≤ 1 MB) |
| `/copy [n] [all]` | copy message `#n` (default: latest from someone else). Copies only the code blocks unless you add `all` |
| `/save [n] [path]` | save message / shared file to disk (never overwrites an existing file) |
| `/expand [n]` | show a long code block in full |
| `/nick <name>`, `/peers`, `/connect <ip[:port]>`, `/clear`, `/quit` | |

Start a message with `//` to send a literal `/`.

## Troubleshooting

- **Nobody shows up**: some hotspots and guest networks enable *client isolation*, which blocks
  devices from talking to each other, and nothing can work around that. If broadcast alone is
  blocked, use `/connect <their ip:port>` (each person's address is shown at startup). Connecting
  to one person is enough, because peers share their peer lists.
- **Copy doesn't work on Linux**: install `wl-clipboard` (Wayland) or `xclip`. Otherwise lanchat
  falls back to OSC 52, which most modern terminals support.

## Build

Requires Go (see `go.mod` for the version).

```sh
go test ./...
./build.sh            # → dist/lanchat-{linux,darwin,windows}-{amd64,arm64}
```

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
