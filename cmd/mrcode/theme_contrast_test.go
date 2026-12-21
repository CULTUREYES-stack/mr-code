package main

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// relativeLuminance is the WCAG 2.x relative luminance of a #RRGGBB colour.
func relativeLuminance(hex string) float64 {
	h := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(h) != 6 {
		return 0
	}
	n, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return 0
	}
	var sum float64
	for i, weight := range []float64{0.0722, 0.7152, 0.2126} {
		v := float64(n>>(8*i)&255) / 255
		if v <= 0.04045 {
			sum += weight * (v / 12.92)
		} else {
			sum += weight * math.Pow((v+0.055)/1.055, 2.4)
		}
	}
	return sum
}

// contrastRatio is the WCAG contrast ratio of two #RRGGBB colours:
// (L1 + 0.05) / (L2 + 0.05), lighter over darker.
func contrastRatio(a, b string) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// themeRow returns the themes entry with the given name.
func themeRow(t *testing.T, name string) theme {
	t.Helper()
	for _, row := range themes {
		if row.name == name {
			return row
		}
	}
	t.Fatalf("themes has no %q row", name)
	return theme{}
}

// TestThemeContrastCultureyesTokens asserts the R5 CULTUREYES colours by
// exact value and the readable contrast of each text colour on the current
// theme's ground.
func TestThemeContrastCultureyesTokens(t *testing.T) {
	dark := themeRow(t, "dark")
	light := themeRow(t, "light")

	wantDark := map[string]struct{ got, want lipgloss.Color }{
		"accent": {dark.accent, "#B68BFF"},
		"muted":  {dark.muted, "#A2ABB5"},
		"add":    {dark.add, "#3FB950"},
		"del":    {dark.del, "#F47067"},
		"tool":   {dark.tool, "#5CB5FF"},
		"text":   {dark.text, "#EDEEF7"},
		"back":   {dark.back, "#0B0C14"},
	}
	for role, v := range wantDark {
		if v.got != v.want {
			t.Errorf("dark %s = %s, want %s", role, v.got, v.want)
		}
	}
	wantLight := map[string]struct{ got, want lipgloss.Color }{
		"accent": {light.accent, "#4161FB"},
		"muted":  {light.muted, "#5F6168"},
		"add":    {light.add, "#1A7F37"},
		"del":    {light.del, "#CF222E"},
		"tool":   {light.tool, "#0E7490"},
		"text":   {light.text, "#1B1F24"},
		"back":   {light.back, "#FCFBFD"},
	}
	for role, v := range wantLight {
		if v.got != v.want {
			t.Errorf("light %s = %s, want %s", role, v.got, v.want)
		}
	}
	// The light muted is the exact cultureyes.ae muted, not the old #536170.
	if light.muted == "#536170" {
		t.Errorf("light muted is still the old #536170, want the site muted #5F6168")
	}

	// The brand mark keeps the exact site blue and violet, Bold. The style's
	// foreground is the exact hex; the rendered ANSI is that colour's own
	// truecolor sequence (lipgloss converts the hex itself, so the RGB bytes
	// come from the colour rather than a hand-typed number).
	if got := brandBlue.GetForeground(); got != lipgloss.Color("#1494FA") {
		t.Errorf("brandBlue foreground = %s, want the exact site blue #1494FA", got)
	}
	if got := brandViolet.GetForeground(); got != lipgloss.Color("#8531FC") {
		t.Errorf("brandViolet foreground = %s, want the exact site violet #8531FC", got)
	}
	if !brandBlue.GetBold() || !brandViolet.GetBold() {
		t.Errorf("the brand mark styles are not bold")
	}
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(before)
	blueSeq := lipgloss.ColorProfile().Color(string(lipgloss.Color("#1494FA"))).Sequence(false)
	violetSeq := lipgloss.ColorProfile().Color(string(lipgloss.Color("#8531FC"))).Sequence(false)
	if got := brandBlue.Render("C"); !strings.Contains(got, blueSeq) || !strings.Contains(got, "C") {
		t.Errorf("brandBlue does not render the exact site blue #1494FA (%s): %q", blueSeq, got)
	}
	if got := brandViolet.Render("✓"); !strings.Contains(got, violetSeq) || !strings.Contains(got, "✓") {
		t.Errorf("brandViolet does not render the exact site violet #8531FC (%s): %q", violetSeq, got)
	}
}

// TestThemeContrastRatiosDocumented checks every role in the readability set
// against its own ground at 4.5:1 or more, and that the ratios written in
// theme.go's table match the real WCAG numbers (to 0.05, so a rounding
// change never breaks it).
func TestThemeContrastRatiosDocumented(t *testing.T) {
	cases := []struct {
		theme string
		role  string
		hex   string
		ratio float64
	}{
		{"dark", "text", "#EDEEF7", 16.9},
		{"dark", "accent", "#B68BFF", 7.5},
		{"dark", "muted", "#A2ABB5", 8.4},
		{"dark", "tool", "#5CB5FF", 8.8},
		{"dark", "add", "#3FB950", 7.7},
		{"dark", "del", "#F47067", 6.8},
		{"light", "text", "#1B1F24", 16.1},
		{"light", "accent", "#4161FB", 4.7},
		{"light", "muted", "#5F6168", 6.0},
		{"light", "tool", "#0E7490", 5.2},
		{"light", "add", "#1A7F37", 4.9},
		{"light", "del", "#CF222E", 5.2},
	}
	for _, tc := range cases {
		row := themeRow(t, tc.theme)
		var got lipgloss.Color
		switch tc.role {
		case "text":
			got = row.text
		case "accent":
			got = row.accent
		case "muted":
			got = row.muted
		case "tool":
			got = row.tool
		case "add":
			got = row.add
		case "del":
			got = row.del
		}
		if got != lipgloss.Color(tc.hex) {
			t.Errorf("%s %s = %s, want %s", tc.theme, tc.role, got, tc.hex)
		}
		ratio := contrastRatio(tc.hex, string(row.back))
		if ratio < 4.5 {
			t.Errorf("%s %s %s on %s reads %.2f:1, below 4.5:1", tc.theme, tc.role, tc.hex, row.back, ratio)
		}
		if math.Abs(ratio-tc.ratio) > 0.05 {
			t.Errorf("%s %s %s on %s reads %.2f:1, but the documented ratio is %.1f", tc.theme, tc.role, tc.hex, row.back, ratio, tc.ratio)
		}
	}
	// The exact site tokens the comment names: #8531FC reads 3.6 on #0B0C14
	// and #1494FA reads 3.1 on #FCFBFD, which is why tints are used.
	if r := contrastRatio("#8531FC", "#0B0C14"); r >= 4.5 {
		t.Errorf("#8531FC on #0B0C14 reads %.2f; the tests assume it is under 4.5", r)
	}
	if r := contrastRatio("#1494FA", "#FCFBFD"); r >= 4.5 {
		t.Errorf("#1494FA on #FCFBFD reads %.2f; the tests assume it is under 4.5", r)
	}
}

// TestThemeContrastOtherThemesUnchanged spots the optional themes so nobody
// changed them while editing the CULTUREYES rows.
func TestThemeContrastOtherThemesUnchanged(t *testing.T) {
	checks := []struct {
		name                    string
		accent, muted, add, del string
		tool, text, back        string
	}{
		{"monokai", "#BED293", "#AAA89A", "#B2CB84", "#F2777A", "#8FC6D4", "#F8F8F2", "#272822"},
		{"ocean", "#8ABDE0", "#9CAFC1", "#86C6B0", "#E06C75", "#9FD3D8", "#DCE6EE", "#0F1C28"},
		{"nord", "#88C0D0", "#8F9BB3", "#A3BE8C", "#BF616A", "#81A1C1", "#E5E9F0", "#2E3440"},
		{"cyber", "#00FFA3", "#8A8A8A", "#7CFF6B", "#FF5F87", "#00D7FF", "#E0E0E0", "#050505"},
		{"terminal", "#A07CFB", "#A2ABB5", "#91C0A5", "#E06C75", "#7FB3C8", "", ""},
	}
	if len(themes) != len(checks)+2 {
		t.Fatalf("themes has %d rows, want %d (dark, light and 5 optional)", len(themes), len(checks)+2)
	}
	for _, c := range checks {
		row := themeRow(t, c.name)
		if row.accent != lipgloss.Color(c.accent) || row.muted != lipgloss.Color(c.muted) ||
			row.add != lipgloss.Color(c.add) || row.del != lipgloss.Color(c.del) ||
			row.tool != lipgloss.Color(c.tool) || row.text != lipgloss.Color(c.text) ||
			row.back != lipgloss.Color(c.back) {
			t.Errorf("%s row changed: %+v", c.name, row)
		}
	}
}

// TestThemeContrastDocsTable: docs/usage.md carries the "Colors" contrast
// table, and every hex and ratio in it is the current theme's own value and
// its real WCAG ratio (so the guide cannot drift from theme.go).
func TestThemeContrastDocsTable(t *testing.T) {
	guide, err := os.ReadFile("../../docs/usage.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(guide), "\r\n", "\n")
	header := "| role | dark theme (ground #0B0C14) | ratio | light theme (ground #FCFBFD) | ratio |"
	if !strings.Contains(text, header) {
		t.Fatalf("docs/usage.md lacks the Colors contrast table header %q", header)
	}
	at := strings.Index(text, header)
	table := text[at:]
	if end := strings.Index(table, "\n\n"); end >= 0 {
		table = table[:end]
	}
	rows := map[string]string{}
	for _, line := range strings.Split(table, "\n") {
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 5 {
			continue
		}
		rows[strings.TrimSpace(cells[0])] = strings.TrimSpace(cells[1]) + " | " + strings.TrimSpace(cells[2]) + " | " + strings.TrimSpace(cells[3]) + " | " + strings.TrimSpace(cells[4])
	}
	dark := themeRow(t, "dark")
	light := themeRow(t, "light")
	// The two grounds named in the header are the theme backgrounds.
	if dark.back != "#0B0C14" || light.back != "#FCFBFD" {
		t.Fatalf("theme grounds are dark %s light %s, want #0B0C14 and #FCFBFD", dark.back, light.back)
	}
	// Each readable role names the current hex in the dark and light columns,
	// and its ratio is the real WCAG ratio against that ground.
	check := []struct {
		row        string
		darkHex    lipgloss.Color
		lightHex   lipgloss.Color
		darkRatio  float64
		lightRatio float64
	}{
		{"text", dark.text, light.text, 16.9, 16.1},
		{"accent", dark.accent, light.accent, 7.5, 4.7},
		{"muted", dark.muted, light.muted, 8.4, 6.0},
		{"tool", dark.tool, light.tool, 8.8, 5.2},
		{"done", dark.add, light.add, 7.7, 4.9},
		{"danger / deleted", dark.del, light.del, 6.8, 5.2},
	}
	for _, c := range check {
		line, ok := rows[c.row]
		if !ok {
			t.Fatalf("docs/usage.md contrast table lacks the %q row", c.row)
		}
		if !strings.Contains(line, string(c.darkHex)) {
			t.Errorf("docs row %q does not name the dark hex %s: %q", c.row, c.darkHex, line)
		}
		if !strings.Contains(line, string(c.lightHex)) {
			t.Errorf("docs row %q does not name the light hex %s: %q", c.row, c.lightHex, line)
		}
		if got := contrastRatio(string(c.darkHex), string(dark.back)); math.Abs(got-c.darkRatio) > 0.05 {
			t.Errorf("docs row %q dark ratio %.1f is not the real %.2f", c.row, c.darkRatio, got)
		}
		if got := contrastRatio(string(c.lightHex), string(light.back)); math.Abs(got-c.lightRatio) > 0.05 {
			t.Errorf("docs row %q light ratio %.1f is not the real %.2f", c.row, c.lightRatio, got)
		}
		if !strings.Contains(line, strconv.FormatFloat(c.darkRatio, 'f', 1, 64)) || !strings.Contains(line, strconv.FormatFloat(c.lightRatio, 'f', 1, 64)) {
			t.Errorf("docs row %q does not print both ratios %.1f and %.1f: %q", c.row, c.darkRatio, c.lightRatio, line)
		}
	}
	if brandBlue.GetForeground() != lipgloss.Color("#1494FA") || brandViolet.GetForeground() != lipgloss.Color("#8531FC") {
		t.Errorf("the brand mark no longer holds #1494FA / #8531FC")
	}
}
