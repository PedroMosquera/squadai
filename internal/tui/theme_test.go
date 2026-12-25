package tui

import (
	"math"
	"strconv"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	sum := 0.0
	for i, weight := range []float64{0.2126, 0.7152, 0.0722} {
		n, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatalf("color %q: %v", hex, err)
		}
		c := float64(n) / 255
		if c <= 0.03928 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		sum += weight * c
	}
	return sum
}

func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	x, y := luminance(t, a), luminance(t, b)
	return (math.Max(x, y) + 0.05) / (math.Min(x, y) + 0.05)
}

func TestTheme_AC_6_TextIsReadableOnDarkAndLight(t *testing.T) {
	const readable = 4.5
	darkBackgrounds := []string{"#000000", "#1E1E1E", "#282C34"}
	lightBackgrounds := []string{"#FFFFFF", "#FAFAFA"}
	for name, c := range map[string]lipgloss.AdaptiveColor{
		"brand": colorBrand, "aqua": colorAqua, "muted": colorMuted,
		"good": colorGood, "warn": colorWarn, "bad": colorBad,
	} {
		for _, bg := range darkBackgrounds {
			if got := contrast(t, c.Dark, bg); got < readable {
				t.Errorf("%s on %s has a contrast of %.1f, want at least %.1f", name, bg, got, readable)
			}
		}
		for _, bg := range lightBackgrounds {
			if got := contrast(t, c.Light, bg); got < readable {
				t.Errorf("%s on %s has a contrast of %.1f, want at least %.1f", name, bg, got, readable)
			}
		}
	}
	for theme, row := range map[string][2]string{
		"dark":  {colorSelectedText.Dark, colorSelectedFill.Dark},
		"light": {colorSelectedText.Light, colorSelectedFill.Light},
	} {
		if got := contrast(t, row[0], row[1]); got < readable {
			t.Errorf("the selected row on %s has a contrast of %.1f, want at least %.1f", theme, got, readable)
		}
	}
}
