package tui

import (
	"image/color"
	"math"
)

// relLuminance is the WCAG relative luminance of c.
func relLuminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v>>8) / 255
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// contrastRatio is the WCAG contrast ratio of a and b, from 1 to 21.
func contrastRatio(a, b color.Color) float64 {
	la, lb := relLuminance(a), relLuminance(b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

// lstar is the CIE L* of c, 0 (black) to 100 (white).
func lstar(c color.Color) float64 {
	y := relLuminance(c)
	if y > 0.008856 {
		return 116*math.Cbrt(y) - 16
	}
	return 903.3 * y
}

func channels(c color.Color) (r, g, b float64) {
	cr, cg, cb, _ := c.RGBA()
	return float64(cr >> 8), float64(cg >> 8), float64(cb >> 8)
}

func rgb(r, g, b float64) color.Color {
	ch := func(v float64) uint8 { return uint8(math.Round(math.Max(0, math.Min(255, v)))) }
	return color.RGBA{R: ch(r), G: ch(g), B: ch(b), A: 0xff}
}

// mixColor moves a toward b by k (0 gives a, 1 gives b), per sRGB channel, as
// Flutter's Color.lerp does.
func mixColor(a, b color.Color, k float64) color.Color {
	ar, ag, ab := channels(a)
	br, bg, bb := channels(b)
	return rgb(ar+(br-ar)*k, ag+(bg-ag)*k, ab+(bb-ab)*k)
}

// rgbToHSL returns the HSL hue (degrees), saturation and lightness (0 to 1)
// of c.
func rgbToHSL(c color.Color) (h, s, l float64) {
	r, g, b := channels(c)
	r, g, b = r/255, g/255, b/255
	hi, lo := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	l = (hi + lo) / 2
	d := hi - lo
	if d == 0 {
		return 0, 0, l
	}
	switch hi {
	case r:
		h = 60 * math.Mod((g-b)/d, 6)
	case g:
		h = 60 * ((b-r)/d + 2)
	default:
		h = 60 * ((r-g)/d + 4)
	}
	if h < 0 {
		h += 360
	}
	s = d / (1 - math.Abs(2*l-1))
	return h, s, l
}

func hslToRGB(h, s, l float64) color.Color {
	ch := (1 - math.Abs(2*l-1)) * s
	x := ch * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := l - ch/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g = ch, x
	case h < 120:
		r, g = x, ch
	case h < 180:
		g, b = ch, x
	case h < 240:
		g, b = x, ch
	case h < 300:
		r, b = x, ch
	default:
		r, b = ch, x
	}
	return rgb((r+m)*255, (g+m)*255, (b+m)*255)
}

// toMark moves the HSL lightness of c until it reaches target on both a and
// b: up on a dark background, down on a light one. The hue and saturation
// stay.
func toMark(dark bool, c, a, b color.Color, target float64) color.Color {
	h, s, l := rgbToHSL(c)
	x := c
	for contrastRatio(x, a) < target || contrastRatio(x, b) < target {
		if dark {
			if l >= 1 {
				break
			}
			l = math.Min(1, l+0.005)
		} else {
			if l <= 0 {
				break
			}
			l = math.Max(0, l-0.005)
		}
		x = hslToRGB(h, s, l)
	}
	return x
}

// inlineCodeFor is the string color, moved until it reads as text on the
// raised surface code spans sit on.
func inlineCodeFor(t themeTokens) color.Color {
	target := math.Min(4.5, 0.9*contrastRatio(t.text, t.canvas))
	return toMark(t.dark, t.syntax.str, t.surfaceRaised, t.surfaceRaised, target)
}

// moreReadableOn returns whichever of x and y reads better on fill.
func moreReadableOn(fill, x, y color.Color) color.Color {
	if contrastRatio(x, fill) >= contrastRatio(y, fill) {
		return x
	}
	return y
}
