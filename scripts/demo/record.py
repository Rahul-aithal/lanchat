#!/usr/bin/env python3
"""Record a scripted lanchat session to video.

Runs the real app in a pty, interprets its output with a small VT emulator,
drives it with scripted keystrokes, renders frames with PIL and pipes them to
ffmpeg. Run it through scripts/demo/record.sh, which builds what it needs.
Usage: record.py <outdir> <bindir with lanchat, demobot and shim/>
"""
import fcntl, os, random, re, select, signal, struct, subprocess, sys, termios, threading, time, unicodedata
from PIL import Image, ImageDraw, ImageFont

OUT, HERE = sys.argv[1], sys.argv[2]
COLS, ROWS = 100, 28
FPS = 15
FONT_DIR = os.path.expanduser("~/.local/share/fonts")
FONT_SIZE = 17

BG = (17, 22, 29)
FG = (230, 237, 243)
PAL16 = ["#484f58", "#ff7b72", "#3fb950", "#d29922", "#58a6ff", "#bc8cff", "#39c5cf", "#b1bac4",
         "#6e7681", "#ffa198", "#56d364", "#e3b341", "#79c0ff", "#d2a8ff", "#56d4dd", "#f0f6fc"]
PAL16 = [tuple(int(h[i:i + 2], 16) for i in (1, 3, 5)) for h in PAL16]


def color256(n):
    if n < 16:
        return PAL16[n]
    if n < 232:
        n -= 16
        lv = [0, 95, 135, 175, 215, 255]
        return (lv[n // 36], lv[(n // 6) % 6], lv[n % 6])
    g = 8 + 10 * (n - 232)
    return (g, g, g)


DEFAULT = (None, None, False, False, False, False, False)  # fg bg bold faint italic underline reverse


class Term:
    def __init__(self, cols, rows, reply):
        self.cols, self.rows, self.reply = cols, rows, reply
        self.lock = threading.Lock()
        self.reset()

    def reset(self):
        self.grid = [[(" ", DEFAULT) for _ in range(self.cols)] for _ in range(self.rows)]
        self.x = self.y = 0
        self.style = DEFAULT
        self.wrap_pending = False
        self.cursor_visible = True
        self.top, self.bot = 0, self.rows - 1
        self.saved = (0, 0)
        self.state = "ground"
        self.buf = ""

    # -- helpers
    def blank(self):
        return (" ", (None, self.style[1], False, False, False, False, False))

    def scroll_up(self, n=1):
        for _ in range(n):
            del self.grid[self.top]
            self.grid.insert(self.bot, [self.blank() for _ in range(self.cols)])

    def scroll_down(self, n=1):
        for _ in range(n):
            del self.grid[self.bot]
            self.grid.insert(self.top, [self.blank() for _ in range(self.cols)])

    def linefeed(self):
        if self.y == self.bot:
            self.scroll_up()
        elif self.y < self.rows - 1:
            self.y += 1

    def put(self, ch):
        w = 2 if unicodedata.east_asian_width(ch) in ("W", "F") else 1
        if unicodedata.combining(ch):
            return
        if self.wrap_pending:
            self.x = 0
            self.linefeed()
            self.wrap_pending = False
        if self.x + w > self.cols:
            self.x = 0
            self.linefeed()
        self.grid[self.y][self.x] = (ch, self.style)
        if w == 2 and self.x + 1 < self.cols:
            self.grid[self.y][self.x + 1] = ("", self.style)
        self.x += w
        if self.x >= self.cols:
            self.x = self.cols - 1
            self.wrap_pending = True

    def clamp(self):
        self.x = max(0, min(self.cols - 1, self.x))
        self.y = max(0, min(self.rows - 1, self.y))
        self.wrap_pending = False

    # -- parser
    def feed(self, text):
        with self.lock:
            for ch in text:
                self.step(ch)

    def step(self, ch):
        st = self.state
        if st == "ground":
            o = ord(ch)
            if ch == "\x1b":
                self.state = "esc"
            elif ch == "\r":
                self.x = 0
                self.wrap_pending = False
            elif ch == "\n" or ch == "\x0b" or ch == "\x0c":
                self.linefeed()
                self.wrap_pending = False
            elif ch == "\b":
                self.x = max(0, self.x - 1)
                self.wrap_pending = False
            elif ch == "\t":
                self.x = min(self.cols - 1, (self.x // 8 + 1) * 8)
            elif o < 32 or o == 127:
                pass
            else:
                self.put(ch)
        elif st == "esc":
            self.state = "ground"
            if ch == "[":
                self.state, self.buf = "csi", ""
            elif ch == "]":
                self.state, self.buf = "osc", ""
            elif ch in "()*+":
                self.state = "charset"
            elif ch == "7":
                self.saved = (self.x, self.y)
            elif ch == "8":
                self.x, self.y = self.saved
                self.clamp()
            elif ch == "M":
                if self.y == self.top:
                    self.scroll_down()
                else:
                    self.y = max(0, self.y - 1)
            elif ch == "D":
                self.linefeed()
            elif ch == "E":
                self.x = 0
                self.linefeed()
            elif ch == "c":
                self.reset()
            elif ch == "P" or ch == "_" or ch == "^":
                self.state, self.buf = "str", ""
        elif st == "charset":
            self.state = "ground"
        elif st == "osc":
            if ch == "\x07":
                self.osc(self.buf)
                self.state = "ground"
            elif ch == "\x1b":
                self.state = "osc_esc"
            else:
                self.buf += ch
        elif st == "osc_esc":
            self.osc(self.buf)
            self.state = "ground"
        elif st == "str":  # DCS/APC/PM: skip to ST
            if ch == "\x1b":
                self.state = "str_esc"
        elif st == "str_esc":
            self.state = "ground" if ch == "\\" else "str"
        elif st == "csi":
            if 0x40 <= ord(ch) <= 0x7e:
                self.csi(self.buf, ch)
                self.state = "ground"
            else:
                self.buf += ch

    def osc(self, s):
        code, _, arg = s.partition(";")
        if arg == "?" and code in ("10", "11"):
            c = FG if code == "10" else BG
            self.reply("\x1b]%s;rgb:%02x%02x/%02x%02x/%02x%02x\x07" % (code, c[0], c[0], c[1], c[1], c[2], c[2]))

    def csi(self, params, final):
        priv = ""
        if params and params[0] in "?>=<":
            priv, params = params[0], params[1:]
        inter = ""
        while params and not (params[-1].isdigit() or params[-1] in ";:"):
            inter, params = params[-1] + inter, params[:-1]
        if inter:
            return  # e.g. DECRQM "$p": unsupported, no reply
        ps = [int(p) if p.isdigit() else None for p in params.split(";")] if params else []

        def p(i, d=1):
            v = ps[i] if i < len(ps) else None
            return d if v in (None, 0) else v

        f = final
        if f == "m" and not priv:
            self.sgr(params)
        elif f in "Hf":
            self.y, self.x = p(0) - 1, p(1) - 1
            self.clamp()
        elif f == "A":
            self.y = max(self.top if self.y >= self.top else 0, self.y - p(0))
            self.wrap_pending = False
        elif f == "B":
            self.y = min(self.bot if self.y <= self.bot else self.rows - 1, self.y + p(0))
            self.wrap_pending = False
        elif f == "C":
            self.x += p(0)
            self.clamp()
        elif f == "D":
            self.x -= p(0)
            self.clamp()
        elif f == "E":
            self.y += p(0)
            self.x = 0
            self.clamp()
        elif f == "F":
            self.y -= p(0)
            self.x = 0
            self.clamp()
        elif f == "G" or f == "`":
            self.x = p(0) - 1
            self.clamp()
        elif f == "d":
            self.y = p(0) - 1
            self.clamp()
        elif f == "J":
            m = ps[0] if ps and ps[0] is not None else 0
            rows = {0: range(self.y + 1, self.rows), 1: range(0, self.y), 2: range(self.rows), 3: range(self.rows)}[m]
            for r in rows:
                self.grid[r] = [self.blank() for _ in range(self.cols)]
            if m == 0:
                for c in range(self.x, self.cols):
                    self.grid[self.y][c] = self.blank()
            elif m == 1:
                for c in range(0, self.x + 1):
                    self.grid[self.y][c] = self.blank()
        elif f == "K":
            m = ps[0] if ps and ps[0] is not None else 0
            rng = {0: range(self.x, self.cols), 1: range(0, self.x + 1), 2: range(self.cols)}[m]
            for c in rng:
                self.grid[self.y][c] = self.blank()
        elif f == "X":
            for c in range(self.x, min(self.cols, self.x + p(0))):
                self.grid[self.y][c] = self.blank()
        elif f == "P":
            row = self.grid[self.y]
            n = min(p(0), self.cols - self.x)
            del row[self.x:self.x + n]
            row.extend(self.blank() for _ in range(n))
        elif f == "@":
            row = self.grid[self.y]
            n = min(p(0), self.cols - self.x)
            for _ in range(n):
                row.insert(self.x, self.blank())
            del row[self.cols:]
        elif f == "L":
            if self.top <= self.y <= self.bot:
                for _ in range(p(0)):
                    del self.grid[self.bot]
                    self.grid.insert(self.y, [self.blank() for _ in range(self.cols)])
        elif f == "M":
            if self.top <= self.y <= self.bot:
                for _ in range(p(0)):
                    del self.grid[self.y]
                    self.grid.insert(self.bot, [self.blank() for _ in range(self.cols)])
        elif f == "S":
            self.scroll_up(p(0))
        elif f == "T" and not priv:
            self.scroll_down(p(0))
        elif f == "r":
            self.top, self.bot = p(0) - 1, (ps[1] if len(ps) > 1 and ps[1] else self.rows) - 1
            self.x = self.y = 0
        elif f == "s":
            self.saved = (self.x, self.y)
        elif f == "u":
            self.x, self.y = self.saved
        elif f in "hl" and priv == "?":
            on = f == "h"
            for m in ps:
                if m == 25:
                    self.cursor_visible = on
                elif m in (47, 1047, 1049):
                    self.grid = [[(" ", DEFAULT) for _ in range(self.cols)] for _ in range(self.rows)]
                    if m == 1049 and on:
                        self.saved = (self.x, self.y)
                    self.x = self.y = 0
        elif f == "n" and ps and ps[0] == 6:
            self.reply("\x1b[%d;%dR" % (self.y + 1, self.x + 1))
        elif f == "c" and priv in ("", None) and not ps:
            self.reply("\x1b[?62;22c")

    def sgr(self, params):
        fg, bg, bold, faint, ital, und, rev = self.style
        codes = [int(c) if c.isdigit() else 0 for c in re.split("[;:]", params)] if params else [0]
        i = 0
        while i < len(codes):
            c = codes[i]
            if c == 0:
                fg, bg, bold, faint, ital, und, rev = DEFAULT
            elif c == 1:
                bold = True
            elif c == 2:
                faint = True
            elif c == 3:
                ital = True
            elif c == 4:
                und = True
            elif c == 7:
                rev = True
            elif c == 22:
                bold = faint = False
            elif c == 23:
                ital = False
            elif c == 24:
                und = False
            elif c == 27:
                rev = False
            elif 30 <= c <= 37:
                fg = PAL16[c - 30]
            elif 90 <= c <= 97:
                fg = PAL16[c - 90 + 8]
            elif c == 39:
                fg = None
            elif 40 <= c <= 47:
                bg = PAL16[c - 40]
            elif 100 <= c <= 107:
                bg = PAL16[c - 100 + 8]
            elif c == 49:
                bg = None
            elif c in (38, 48, 58):
                col = None
                if i + 1 < len(codes) and codes[i + 1] == 5 and i + 2 < len(codes):
                    col = color256(codes[i + 2])
                    i += 2
                elif i + 1 < len(codes) and codes[i + 1] == 2 and i + 4 < len(codes):
                    col = tuple(codes[i + 2:i + 5])
                    i += 4
                if c == 38:
                    fg = col
                elif c == 48:
                    bg = col
            i += 1
        self.style = (fg, bg, bold, faint, ital, und, rev)

    def snapshot(self):
        with self.lock:
            return ([row[:] for row in self.grid], (self.x, self.y) if self.cursor_visible else None)

    def text(self):
        with self.lock:
            return "\n".join("".join(c[0] for c in row) for row in self.grid)


# ---------------------------------------------------------------- rendering

fonts = {
    (False, False): ImageFont.truetype(os.path.join(FONT_DIR, "JetBrainsMonoNerdFontMono-Regular.ttf"), FONT_SIZE),
    (True, False): ImageFont.truetype(os.path.join(FONT_DIR, "JetBrainsMonoNerdFontMono-Bold.ttf"), FONT_SIZE),
    (False, True): ImageFont.truetype(os.path.join(FONT_DIR, "JetBrainsMonoNerdFontMono-Italic.ttf"), FONT_SIZE),
}
fonts[(True, True)] = fonts[(True, False)]
CW = fonts[(False, False)].getlength("M")
CH = round(FONT_SIZE * 1.38)
ASC = fonts[(False, False)].getmetrics()[0]
BASE_OFF = (CH - (ASC + fonts[(False, False)].getmetrics()[1])) // 2

PAD = 18
TITLE_H = 38
CAP_H = 54
TW, TH = int(COLS * CW + 0.999), ROWS * CH
W = (TW + 2 * PAD + 1) // 2 * 2
H = (TITLE_H + TH + 2 * PAD - 6 + CAP_H + 1) // 2 * 2
cap_font = ImageFont.truetype(os.path.join(FONT_DIR, "JetBrainsMonoNerdFontMono-Regular.ttf"), 18)
title_font = ImageFont.truetype(os.path.join(FONT_DIR, "JetBrainsMonoNerdFontMono-Regular.ttf"), 14)


def chrome():
    img = Image.new("RGB", (W, H), BG)
    d = ImageDraw.Draw(img)
    d.rectangle([0, 0, W, TITLE_H], fill=(22, 27, 34))
    d.line([0, TITLE_H, W, TITLE_H], fill=(42, 49, 60))
    for i, c in enumerate([(255, 95, 87), (254, 188, 46), (40, 200, 64)]):
        cx = 22 + i * 22
        d.ellipse([cx - 6, TITLE_H // 2 - 6, cx + 6, TITLE_H // 2 + 6], fill=c)
    t = "alex@laptop: lanchat"
    d.text(((W - d.textlength(t, font=title_font)) / 2, TITLE_H // 2), t, font=title_font, fill=(154, 164, 175), anchor="lm")
    cy = H - CAP_H
    d.rectangle([0, cy, W, H], fill=(13, 17, 23))
    d.line([0, cy, W, cy], fill=(42, 49, 60))
    return img


CHROME = chrome()


def blend(a, b, t):
    return tuple(int(a[i] * (1 - t) + b[i] * t) for i in range(3))


def render(snap, caption):
    grid, cur = snap
    img = CHROME.copy()
    d = ImageDraw.Draw(img)
    ox, oy = PAD, TITLE_H + PAD - 6
    for r, row in enumerate(grid):
        y = oy + r * CH
        c = 0
        while c < COLS:
            ch, st = row[c]
            # gather a run of identical style
            run = [ch]
            c2 = c + 1
            while ch not in "│─" and c2 < COLS and row[c2][1] == st and row[c2][0] not in "│─":
                run.append(row[c2][0])
                c2 += 1
            fg, bg, bold, faint, ital, und, rev = st
            fgc, bgc = fg or FG, bg
            if rev:
                fgc, bgc = (bg or BG), (fg or FG)
            if faint:
                fgc = blend(fgc, BG, 0.45)
            x0 = ox + c * CW
            x1 = ox + c2 * CW
            if bgc is not None and bgc != BG:
                d.rectangle([x0, y, x1 - 1, y + CH - 1], fill=bgc)
            if cur and cur[1] == r and c <= cur[0] < c2:
                cx = ox + cur[0] * CW
                d.rectangle([cx, y, cx + CW - 1, y + CH - 1], fill=(200, 209, 217))
            s = "".join(run)
            if s.strip():
                if s in ("│", "─"):
                    if s == "│":
                        mx = x0 + CW / 2
                        d.line([mx, y, mx, y + CH], fill=fgc, width=1)
                    else:
                        my = y + CH // 2
                        d.line([x0, my, x1, my], fill=fgc, width=1)
                else:
                    d.text((x0, y + BASE_OFF), s, font=fonts[(bold, ital)], fill=fgc)
            if und:
                d.line([x0, y + CH - 3, x1, y + CH - 3], fill=fgc)
            c = c2
    if caption:
        d.text((W / 2, H - CAP_H / 2), caption, font=cap_font, fill=(214, 220, 226), anchor="mm")
    return img


# ---------------------------------------------------------------- masking

def local_ips():
    out = subprocess.run(["ip", "-4", "-o", "addr", "show"], capture_output=True, text=True).stdout
    return sorted(set(re.findall(r"inet (\d+\.\d+\.\d+\.\d+)", out)) - {"127.0.0.1"}, key=len, reverse=True)


def fake_ip(ip, k):
    """A plausible private address of the same length, so layout is unchanged."""
    third = ["1", "10", "100"]
    last = [["5", "7", "9", "4"], ["23", "42", "57", "31"], ["105", "142", "187", "116"]]
    split = {3: (1, 1), 4: (1, 2), 5: (1, 3), 6: (2, 3), 7: (3, 3)}
    n = len(ip)
    prefix = "192.168." if n >= 11 else "10.0."
    a, b = split.get(n - len(prefix), (1, 1))
    return prefix + third[a - 1] + "." + last[b - 1][k % 4]


MASKS = [(re.compile(r"(?<![\d.])" + re.escape(ip) + r"(?!\d)"), fake_ip(ip, k)) for k, ip in enumerate(local_ips())]


def mask(s):
    for rx, fake in MASKS:
        s = rx.sub(fake, s)
    return s


# ---------------------------------------------------------------- session

class Session:
    def __init__(self):
        self.term = Term(COLS, ROWS, self.reply)
        self.caption = ""
        self.frames = []  # (t, snapshot, caption)
        self.t0 = time.time()
        self.proc = None
        self.master = None
        self.stop = threading.Event()

    def start(self):
        self.t0 = time.time()
        threading.Thread(target=self.sampler, daemon=True).start()

    def reply(self, s):
        if self.master is not None:
            os.write(self.master, s.encode())

    def sampler(self):
        n = 0
        while not self.stop.is_set():
            target = self.t0 + n / FPS
            dt = target - time.time()
            if dt > 0:
                time.sleep(dt)
            self.frames.append((self.term.snapshot(), self.caption))
            n += 1

    def spawn(self, argv, env):
        master, slave = os.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, COLS, 0, 0))
        self.proc = subprocess.Popen(argv, stdin=slave, stdout=slave, stderr=slave, env=env, start_new_session=True,
                                     preexec_fn=lambda: fcntl.ioctl(0, termios.TIOCSCTTY, 0))
        os.close(slave)
        self.master = master
        threading.Thread(target=self.reader, daemon=True).start()

    def reader(self):
        import codecs
        dec = codecs.getincrementaldecoder("utf-8")("replace")
        carry = ""
        while True:
            r, _, _ = select.select([self.master], [], [], 0.04)
            if not r:
                if carry:
                    self.term.feed(mask(carry))
                    carry = ""
                continue
            try:
                data = os.read(self.master, 65536)
            except OSError:
                break
            if not data:
                break
            s = carry + dec.decode(data)
            m = re.search(r"[\d.]+$", s)  # an address may continue in the next read
            cut = m.start() if m and len(s) - m.start() <= 15 else len(s)
            s, carry = s[:cut], s[cut:]
            self.term.feed(mask(s))

    def send(self, s):
        os.write(self.master, s.encode())

    def wait_for(self, text, timeout=20):
        end = time.time() + timeout
        while time.time() < end:
            if text in self.term.text():
                return
            time.sleep(0.03)
        raise SystemExit("timed out waiting for %r\n%s" % (text, self.term.text()))


rng = random.Random(7)


def pause(s):
    time.sleep(s)


def type_into(fn, text, base=0.055):
    for ch in text:
        fn(ch)
        time.sleep(base + rng.uniform(-0.02, 0.05) + (0.12 if ch in " ,." and rng.random() < 0.25 else 0))


def main():
    shim = os.path.join(HERE, "shim")
    env = {k: v for k, v in os.environ.items() if k not in ("LANCHAT_ROOM",)}
    env.update(TERM="xterm-256color", COLORTERM="truecolor", LANG="C.UTF-8", LC_ALL="C.UTF-8",
               PATH=shim + ":" + env.get("PATH", ""))
    bots = subprocess.Popen([os.path.join(HERE, "demobot")], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    time.sleep(1.0)

    s = Session()
    try:
        prompt = "\x1b[38;2;88;166;255m~/projects\x1b[0m \x1b[38;2;63;185;80m$\x1b[0m "
        s.term.feed(prompt)
        s.caption = "Run lanchat on every laptop on the same Wi-Fi"
        s.start()
        pause(1.0)
        type_into(s.term.feed, "lanchat", 0.09)
        pause(0.5)
        s.term.feed("\r\n")
        s.spawn([os.path.join(HERE, "lanchat"), "--nick", "alex", "--port", "47610", "--no-update-check"], env)
        s.wait_for("Room password")
        s.caption = "Pick a room password: same password, same encrypted room"
        pause(1.2)
        type_into(s.send, "demo", 0.12)
        pause(0.4)
        s.send("\r")
        s.wait_for("Welcome to lanchat")
        s.caption = "Everyone in the room shows up automatically. No server, no account"
        s.wait_for("sam joined")
        s.wait_for("priya joined")
        s.wait_for("pushed the login fix")
        pause(1.4)
        s.caption = "Just type and press Enter"
        type_into(s.send, "hey! does anyone have the staging env vars?")
        pause(0.35)
        s.send("\r")
        s.wait_for("LOG_LEVEL")
        s.caption = "Code blocks get syntax highlighting"
        pause(2.2)
        s.caption = "/copy grabs the code from the latest message"
        type_into(s.send, "/copy", 0.09)
        pause(0.35)
        s.send("\r")
        s.wait_for("copied to clipboard")
        pause(1.8)
        s.caption = ""
        type_into(s.send, "thanks! standup at 10:30 today")
        pause(0.35)
        s.send("\r")
        s.wait_for("still on a call")
        pause(1.3)
        s.caption = "Press ↑ to bring back your last message, edit it, resend"
        s.send("\x1b[A")
        pause(1.3)
        for _ in range(len("10:30 today")):
            s.send("\x7f")
            time.sleep(0.05)
        pause(0.3)
        type_into(s.send, "10:45 today")
        pause(0.5)
        s.send("\r")
        s.wait_for("works for me")
        s.caption = "lanchat: chat with everyone on your Wi-Fi"
        pause(3.5)
    finally:
        s.stop.set()
        if s.proc:
            s.proc.kill()
            s.proc.wait()
        bots.send_signal(signal.SIGTERM)
        bots.wait()

    os.makedirs(OUT, exist_ok=True)
    print("frames:", len(s.frames), "size:", W, H, file=sys.stderr)
    ff = subprocess.Popen(["ffmpeg", "-y", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24",
                           "-s", "%dx%d" % (W, H), "-r", str(FPS), "-i", "-",
                           "-c:v", "libx264", "-preset", "veryslow", "-crf", "26", "-tune", "animation",
                           "-pix_fmt", "yuv420p", "-movflags", "+faststart", os.path.join(OUT, "demo.mp4")],
                          stdin=subprocess.PIPE)
    last_key, last_bytes, poster = None, None, None
    for i, (snap, cap) in enumerate(s.frames):
        key = (repr(snap), cap)
        if key != last_key:
            img = render(snap, cap)
            last_bytes, last_key = img.tobytes(), key
            if "works for me" in "".join(c[0] for row in snap[0] for c in row):
                poster = img
        ff.stdin.write(last_bytes)
    ff.stdin.close()
    ff.wait()
    if poster is not None:
        poster.save(os.path.join(OUT, "demo-poster.png"), optimize=True)


if __name__ == "__main__":
    main()
