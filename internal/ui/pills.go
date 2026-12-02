package ui

// Pills for the connection manager, in the style of TideMail's compose footer:
// each key sits in a small rounded pill with its action written beside it, the
// one action that matters most (connect) is tinted green and the ones that
// back out or destroy (esc, delete) are tinted red. Test results use the same
// language as solid pills: green when it worked, red when it did not.

import (
	"fmt"
	"math"
	"strings"

	"github.com/allisonhere/tideui"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Rounded pill ends (Powerline glyphs), as in TideMail's tags. They are
// opt-in (Settings → Pill ends): they need a Nerd Font or a Powerline-patched
// one, and show as boxes without.
const (
	pillCapLeft  = "\ue0b6"
	pillCapRight = "\ue0b4"
)

// pillTone is what a pill says by its color.
type pillTone int

const (
	toneNeutral pillTone = iota
	toneGo               // the action that proceeds: green
	toneStop             // backs out or destroys: red
	toneWarn             // pending or needs a second look: yellow
)

// The fixed alert pairs, the same on every theme so that green always means
// "worked" and red "failed": a bright fill with a dark text color that stays
// readable on it.
var (
	pillGreenFill  = lipgloss.Color("#70C68E")
	pillGreenText  = lipgloss.Color("#2B4D37")
	pillRedFill    = lipgloss.Color("#DD6A6A")
	pillRedText    = lipgloss.Color("#3D1D1D")
	pillYellowFill = lipgloss.Color("#FCD05F")
	pillYellowText = lipgloss.Color("#6C5928")
)

// pillPalette is every color the pills draw with, worked out from the modal
// surface they sit on.
type pillPalette struct {
	surface lipgloss.Color
	text    lipgloss.Color
	plain   bool
	// round draws Powerline half-circle caps on a pill; otherwise it is a
	// padded block, which needs no special font. Both take the same width.
	round bool
}

// pillPaletteFor derives the palette for the current theme. The surface is the
// modal background tideui paints soft panels on; it has to match it exactly,
// since the rounded ends are drawn in the pill's color over that surface.
func (m Model) pillPaletteFor(renderer tideui.Renderer) pillPalette {
	theme := renderer.Styles.Theme
	surface := theme.Overlay
	if surface == "" {
		if isDarkColor(theme.Bg) {
			surface = adjustLightness(theme.Bg, 0.06)
		} else {
			surface = adjustLightness(theme.Bg, -0.06)
		}
	}
	return pillPalette{
		surface: surface,
		text:    readableOn(theme.Fg, surface, textMinContrast),
		plain:   renderer.Styles.PlainUI || !m.showIcons,
		round:   m.pillRound,
	}
}

func (p pillPalette) base() lipgloss.Style { return lipgloss.NewStyle().Background(p.surface) }

// keyPill draws one key as a pill, tinted by tone, and returns it with its
// display width.
func (p pillPalette) keyPill(key string, tone pillTone) string {
	base := p.base()
	if p.plain {
		return base.Foreground(p.text).Render("[" + key + "]")
	}
	bg := mixColors(p.surface, p.text, 0.12)
	fg := readableOn(p.text, bg, textMinContrast)
	switch tone {
	case toneGo:
		bg = mixColors(p.surface, pillGreenFill, 0.16)
		fg = readableOn(pillGreenFill, bg, textMinContrast)
	case toneStop:
		bg = mixColors(p.surface, pillRedFill, 0.16)
		fg = readableOn(pillRedFill, bg, textMinContrast)
	case toneWarn:
		bg = mixColors(p.surface, pillYellowFill, 0.16)
		fg = readableOn(pillYellowFill, bg, textMinContrast)
	}
	return p.pill(key, bg, fg)
}

// pill draws text on a fill: with rounded caps if they were asked for, as a
// padded block otherwise. The two are the same width.
func (p pillPalette) pill(text string, fill, fg lipgloss.Color) string {
	body := lipgloss.NewStyle().Background(fill).Foreground(fg).Bold(true)
	if !p.round {
		return body.Render(" " + text + " ")
	}
	caps := p.base().Foreground(fill)
	return caps.Render(pillCapLeft) + body.Render(text) + caps.Render(pillCapRight)
}

// resultPill draws text as a solid pill: green for a success, red for a
// failure, yellow while it is still pending.
func (p pillPalette) resultPill(text string, tone pillTone) string {
	base := p.base()
	fill, fg := mixColors(p.surface, p.text, 0.18), p.text
	switch tone {
	case toneGo:
		fill, fg = pillGreenFill, pillGreenText
	case toneStop:
		fill, fg = pillRedFill, pillRedText
	case toneWarn:
		fill, fg = pillYellowFill, pillYellowText
	}
	if p.plain {
		return base.Foreground(p.text).Render("[" + strings.ToUpper(text) + "]")
	}
	return p.pill(text, fill, fg)
}

// pillHint is one footer entry: a key in a pill, and what it does.
type pillHint struct {
	key, label string
	tone       pillTone
}

// pillKeyText is how a key reads inside its pill: named keys capitalized and
// control chords as ^X, the way TideMail's footer shows them. Plain terminals
// get the key as written.
func pillKeyText(key string, plain bool) string {
	if plain {
		return key
	}
	switch key {
	case "enter":
		return "Enter"
	case "esc":
		return "Esc"
	case "tab":
		return "Tab"
	case "space":
		return "Space"
	}
	if rest, ok := strings.CutPrefix(key, "ctrl+"); ok {
		return "^" + strings.ToUpper(rest)
	}
	if rest, ok := strings.CutPrefix(key, "alt+"); ok {
		return "⌥" + strings.ToUpper(rest)
	}
	return key
}

// pillHints lays hints out on one line: the key pills with their labels beside
// them. Hints that do not fit are dropped from the end rather than wrapped, so
// the footer stays the height it was given.
func (m Model) pillHints(renderer tideui.Renderer, width int, hints ...pillHint) string {
	p := m.pillPaletteFor(renderer)
	base := p.base()
	gap := base.Render("   ")
	line := base.Render("  ")
	used := 2
	for i, h := range hints {
		label := []rune(h.label)
		if len(label) > 0 {
			label[0] = []rune(strings.ToUpper(string(label[0])))[0]
		}
		part := p.keyPill(pillKeyText(h.key, p.plain), h.tone) + base.Foreground(p.text).Render(" "+string(label))
		w := lipgloss.Width(part)
		if i > 0 {
			w += 3
		}
		if used+w > width {
			break
		}
		if i > 0 {
			line += gap
		}
		line += part
		used += w
	}
	return line + base.Render(strings.Repeat(" ", max(0, width-used)))
}

// noteLines renders a message with a result pill in front of it, wrapped to
// width and cut to splitMessageLines, each line padded out on the surface so
// the panel has no gaps. The pill leads the first line; the rest of the text
// lines up under the words, not the pill.
func (m Model) noteLines(renderer tideui.Renderer, width int, tone pillTone, label, text string) []string {
	p := m.pillPaletteFor(renderer)
	base := p.base()
	pill := p.resultPill(label, tone)
	indent := lipgloss.Width(pill) + 1
	body := base.Foreground(p.text)
	if tone == toneStop {
		body = base.Foreground(readableOn(pillRedFill, p.surface, textMinContrast))
	}
	var out []string
	for i, line := range messageLines(text, max(8, width-2-indent)) {
		lead := base.Render(strings.Repeat(" ", indent))
		if i == 0 {
			lead = pill + base.Render(" ")
		}
		row := base.Render("  ") + lead + body.Render(ansi.Truncate(line, max(1, width-2-indent), ""))
		out = append(out, row+base.Render(strings.Repeat(" ", max(0, width-lipgloss.Width(row)))))
	}
	if len(out) == 0 {
		row := base.Render("  ") + pill
		out = append(out, row+base.Render(strings.Repeat(" ", max(0, width-lipgloss.Width(row)))))
	}
	return out
}

// isDarkColor reports whether c is a dark color, by WCAG luminance.
func isDarkColor(c lipgloss.Color) bool { return relativeLuminance(c) < 0.179 }

// mixColors blends tint into base by amount (0 is base, 1 is tint).
func mixColors(base, tint lipgloss.Color, amount float64) lipgloss.Color {
	br, bg, bb, baseOK := hexToRGB(base)
	tr, tg, tb, tintOK := hexToRGB(tint)
	if !baseOK || !tintOK {
		return base
	}
	amount = math.Max(0, math.Min(1, amount))
	mix := func(a, b float64) int { return int(math.Round((a*(1-amount) + b*amount) * 255)) }
	return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", mix(br, tr), mix(bg, tg), mix(bb, tb)))
}

// adjustLightness shifts a color's HSL lightness by delta, keeping its hue.
// It is tideui's own, so the pill surface matches the soft panel exactly.
func adjustLightness(c lipgloss.Color, delta float64) lipgloss.Color {
	r, g, b, ok := hexToRGB(c)
	if !ok {
		return c
	}
	h, s, l := rgbToHSL(r, g, b)
	l = math.Max(0, math.Min(1, l+delta))
	nr, ng, nb := hslToRGB(h, s, l)
	return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x",
		uint8(math.Round(nr*255)), uint8(math.Round(ng*255)), uint8(math.Round(nb*255))))
}

func rgbToHSL(r, g, b float64) (h, s, l float64) {
	hi := math.Max(r, math.Max(g, b))
	lo := math.Min(r, math.Min(g, b))
	l = (hi + lo) / 2
	if hi == lo {
		return 0, 0, l
	}
	d := hi - lo
	if l > 0.5 {
		s = d / (2 - hi - lo)
	} else {
		s = d / (hi + lo)
	}
	switch hi {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	case b:
		h = (r-g)/d + 4
	}
	return h / 6, s, l
}

func hue2rgb(p, q, t float64) float64 {
	if t < 0 {
		t++
	}
	if t > 1 {
		t--
	}
	switch {
	case t < 1.0/6:
		return p + (q-p)*6*t
	case t < 0.5:
		return q
	case t < 2.0/3:
		return p + (q-p)*(2.0/3-t)*6
	default:
		return p
	}
}

func hslToRGB(h, s, l float64) (r, g, b float64) {
	if s == 0 {
		return l, l, l
	}
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	return hue2rgb(p, q, h+1.0/3), hue2rgb(p, q, h), hue2rgb(p, q, h-1.0/3)
}
