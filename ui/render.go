package ui

import (
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	collapseOver   = 40 // code blocks longer than this are collapsed...
	collapsedLines = 25 // ...to this many lines until /expand
	maxHighlight   = 256 << 10
)

var (
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
	sysStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Italic(true)
	errStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	fenceStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	fileStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("229")).Bold(true)
	headerStyle = lipgloss.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("252"))
	accent      = lipgloss.NewStyle().Foreground(lipgloss.Color("86")).Bold(true)
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
)

func nickStyle(nick string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(nickColor(nick))).Bold(true)
}

// nickColor gives every name its own stable colour: a salted hash picks the
// hue anywhere on the colour wheel, while lightness and saturation stay
// fixed (in OKLCH, which keeps them perceptually even) so every name is
// equally readable on a dark terminal. The same name gets the same colour
// on every machine and every run.
func nickColor(nick string) string {
	h := fnv.New64a()
	// The salt is arbitrary; this one spreads the demo's names (alex, priya,
	// sam) far apart on the wheel.
	h.Write([]byte("lanchat-nick-colour-v214:" + nick))
	hue := float64(h.Sum64()%3600) / 10 // 0.1° steps
	return oklchHex(0.76, 0.14, hue)
}

// oklchHex converts an OKLCH colour to #rrggbb, clipping to the sRGB gamut.
func oklchHex(l, c, hueDeg float64) string {
	hr := hueDeg * math.Pi / 180
	a, b := c*math.Cos(hr), c*math.Sin(hr)
	l_ := l + 0.3963377774*a + 0.2158037573*b
	m_ := l - 0.1055613458*a - 0.0638541728*b
	s_ := l - 0.0894841775*a - 1.2914855480*b
	l3, m3, s3 := l_*l_*l_, m_*m_*m_, s_*s_*s_
	rgb := [3]float64{
		+4.0767416621*l3 - 3.3077115913*m3 + 0.2309699292*s3,
		-1.2684380046*l3 + 2.6097574011*m3 - 0.3413193965*s3,
		-0.0041960863*l3 - 0.7034186147*m3 + 1.7076147010*s3,
	}
	var out [3]int
	for i, v := range rgb {
		v = min(max(v, 0), 1)
		if v <= 0.0031308 { // linear → sRGB gamma
			v *= 12.92
		} else {
			v = 1.055*math.Pow(v, 1/2.4) - 0.055
		}
		out[i] = int(math.Round(v * 255))
	}
	return fmt.Sprintf("#%02x%02x%02x", out[0], out[1], out[2])
}

// sanitize removes terminal control sequences and bidi overrides from
// untrusted text so peers can't mess with your terminal.
func sanitize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteRune(r)
		case r == '\t':
			b.WriteString("    ")
		case r == '\r':
			b.WriteRune('\n')
		case unicode.IsControl(r), r == unicode.ReplacementChar,
			r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
			// drop
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

type segment struct {
	code bool
	lang string
	text string
}

// splitFences splits markdown-style ``` fenced code blocks from prose.
func splitFences(s string) []segment {
	var segs []segment
	var cur []string
	inCode, lang := false, ""
	flush := func() {
		if len(cur) > 0 || inCode {
			segs = append(segs, segment{code: inCode, lang: lang, text: strings.Join(cur, "\n")})
		}
		cur = nil
	}
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			if inCode {
				flush()
				inCode, lang = false, ""
			} else {
				flush()
				inCode, lang = true, strings.TrimSpace(strings.TrimPrefix(t, "```"))
			}
			continue
		}
		cur = append(cur, line)
	}
	flush()
	// drop empty prose segments around code blocks
	out := segs[:0]
	for _, sg := range segs {
		if !sg.code && strings.TrimSpace(sg.text) == "" {
			continue
		}
		out = append(out, sg)
	}
	return out
}

func codeBlocks(s string) []string {
	var out []string
	for _, sg := range splitFences(s) {
		if sg.code {
			out = append(out, sg.text)
		}
	}
	return out
}

func highlight(code, lang, filename string) string {
	if len(code) > maxHighlight {
		return code
	}
	var lx chroma.Lexer
	if lang != "" {
		lx = lexers.Get(lang)
	}
	if lx == nil && filename != "" {
		lx = lexers.Match(filename)
	}
	if lx == nil && len(code) < 32<<10 {
		lx = lexers.Analyse(code)
	}
	if lx == nil {
		return code
	}
	it, err := chroma.Coalesce(lx).Tokenise(nil, code)
	if err != nil {
		return code
	}
	var b strings.Builder
	if err := formatters.TTY256.Format(&b, styles.Get("monokai"), it); err != nil {
		return code
	}
	return b.String()
}

func renderCode(code, lang, filename string, width int, expanded bool, idx int) string {
	code = strings.TrimRight(code, "\n")
	lines := strings.Split(code, "\n")
	hidden := 0
	if !expanded && len(lines) > collapseOver {
		hidden = len(lines) - collapsedLines
		lines = lines[:collapsedLines]
	}
	hl := strings.Split(highlight(strings.Join(lines, "\n"), lang, filename), "\n")
	var b strings.Builder
	b.WriteString(fenceStyle.Render("```" + lang))
	for _, l := range hl {
		b.WriteByte('\n')
		b.WriteString(ansi.Hardwrap(l, width, true))
		b.WriteString("\x1b[0m")
	}
	b.WriteByte('\n')
	b.WriteString(fenceStyle.Render("```"))
	if hidden > 0 {
		b.WriteByte('\n')
		b.WriteString(dimStyle.Render(ansi.Wrap(fmt.Sprintf("… %d more lines  (/expand %d · /copy %d · /save %d)", hidden, idx, idx, idx), width, "")))
	}
	return b.String()
}

func (e *entry) render(width int) string {
	if e.cache != "" && e.cacheW == width {
		return e.cache
	}
	width = max(width, 10)
	var out string
	switch e.kind {
	case kindSys:
		out = sysStyle.Render(ansi.Wrap("── "+e.text, width, ""))
	case kindErr:
		out = errStyle.Render(ansi.Wrap("!! "+e.text, width, ""))
	case kindNotice:
		out = warnStyle.Bold(true).Render(ansi.Wrap("★ "+e.text, width, ""))
	case kindChat:
		m := e.msg
		prefix := dimStyle.Render(fmt.Sprintf("#%d %s ", e.idx, time.UnixMilli(m.Time).Format("15:04"))) +
			nickStyle(m.Nick).Render(m.Nick)
		if e.mine {
			prefix += dimStyle.Render(" (you)")
		}
		if m.File != "" {
			n := strings.Count(strings.TrimRight(m.Text, "\n"), "\n") + 1
			head := prefix + " shared " + fileStyle.Render(m.File) + dimStyle.Render(fmt.Sprintf(" (%d lines, %s)", n, humanSize(len(m.Text))))
			out = ansi.Wrap(head, width, "") + "\n" + renderCode(m.Text, "", m.File, width, e.expanded, e.idx)
			break
		}
		segs := splitFences(m.Text)
		if len(segs) == 1 && !segs[0].code && !strings.Contains(segs[0].text, "\n") {
			out = ansi.Wrap(prefix+": "+segs[0].text, width, "")
			break
		}
		parts := []string{prefix + ":"}
		for _, sg := range segs {
			if sg.code {
				parts = append(parts, renderCode(sg.text, sg.lang, "", width, e.expanded, e.idx))
			} else {
				parts = append(parts, ansi.Wrap(sg.text, width, ""))
			}
		}
		out = strings.Join(parts, "\n")
	}
	e.cache, e.cacheW = out, width
	return out
}

func humanSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
