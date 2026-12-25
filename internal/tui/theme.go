package tui

import "github.com/charmbracelet/lipgloss"

// Every text colour here keeps a contrast of at least 4.5 to 1 on the usual
// dark and light terminal backgrounds; theme_test.go checks it.
var (
	colorBrand = lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#7CA5FF"}
	colorAqua  = lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#5FE0CF"}
	colorMuted = lipgloss.AdaptiveColor{Light: "#5B6472", Dark: "#9AA4B2"}
	colorGood  = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#7BD88F"}
	colorWarn  = lipgloss.AdaptiveColor{Light: "#8A5A00", Dark: "#FFC66D"}
	colorBad   = lipgloss.AdaptiveColor{Light: "#B42318", Dark: "#FF8A80"}

	colorSelectedText = lipgloss.AdaptiveColor{Light: "#10233F", Dark: "#FFFFFF"}
	colorSelectedFill = lipgloss.AdaptiveColor{Light: "#CFE0FF", Dark: "#264478"}

	colorRule = lipgloss.AdaptiveColor{Light: "#B4BBC6", Dark: "#59616F"}
)

var (
	brandStyle    = lipgloss.NewStyle().Foreground(colorBrand).Bold(true)
	aquaStyle     = lipgloss.NewStyle().Foreground(colorAqua).Bold(true)
	headingStyle  = lipgloss.NewStyle().Bold(true)
	mutedStyle    = lipgloss.NewStyle().Foreground(colorMuted)
	ruleStyle     = lipgloss.NewStyle().Foreground(colorRule)
	selectedStyle = lipgloss.NewStyle().Foreground(colorSelectedText).Background(colorSelectedFill).Bold(true)
	successStyle  = lipgloss.NewStyle().Foreground(colorGood)
	warnStyle     = lipgloss.NewStyle().Foreground(colorWarn)
	errorStyle    = lipgloss.NewStyle().Foreground(colorBad)
)
