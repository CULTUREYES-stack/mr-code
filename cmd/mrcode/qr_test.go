package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"rsc.io/qr"
)

// --- a small, real QR decoder for the tests --------------------------------
//
// The tests parse qrBlock's rendered lines back into a module matrix and
// decode it by the QR standard (ISO/IEC 18004): read the 15-bit format
// information around the top-left finder, unmask the data modules, walk the
// two-column zigzag from the bottom-right, undo the block interleaving, drop
// the error-correction bytes and parse the mode segments. It is independent
// of rsc.io/qr's encoder, so a wrong QR in qrBlock is caught.

// qrMatrix is the module matrix, true = dark module.
type qrMatrix [][]bool

// parseQRBlock parses qrBlock's rendered lines back into a module matrix.
// Every line must be n columns wide after stripping colours and use only
// the half-block characters and the space.
func parseQRBlock(t *testing.T, lines []string) qrMatrix {
	t.Helper()
	if len(lines) == 0 {
		t.Fatal("qrBlock returned no lines")
	}
	n := -1
	var rows []bool
	for i, line := range lines {
		plain := []rune(ansi.Strip(line))
		if n < 0 {
			n = len(plain)
		}
		if len(plain) != n {
			t.Fatalf("QR line %d is %d columns wide, want %d", i, len(plain), n)
		}
		top := make([]bool, n)
		bottom := make([]bool, n)
		for x, r := range plain {
			switch r {
			case '█':
				top[x], bottom[x] = true, true
			case '▀':
				top[x], bottom[x] = true, false
			case '▄':
				top[x], bottom[x] = false, true
			case ' ':
				top[x], bottom[x] = false, false
			default:
				t.Fatalf("QR line %d has %q, want only half-blocks and space", i, r)
			}
		}
		rows = append(rows, top...)
		rows = append(rows, bottom...)
	}
	if n < 29 || (n-8-17)%4 != 0 {
		t.Fatalf("QR matrix is %d columns wide, want 4 (quiet) + 17+4k + 4 (quiet)", n)
	}
	m := make(qrMatrix, n)
	for y := 0; y < n; y++ {
		m[y] = rows[y*n : (y+1)*n]
	}
	return m
}

// code strips the 4-module quiet zone and returns the code itself.
func (m qrMatrix) code(t *testing.T) qrMatrix {
	t.Helper()
	n := len(m)
	size := n - 8
	if size < 21 || (size-17)%4 != 0 {
		t.Fatalf("code size %d is not 17+4k", size)
	}
	out := make(qrMatrix, size)
	for y := 0; y < size; y++ {
		out[y] = append([]bool(nil), m[y+4][4:4+size]...)
	}
	return out
}

// decodeQR decodes a module matrix (without quiet zone) at error correction
// level M, versions 1-6. It returns the text the QR carries.
func decodeQR(t *testing.T, c qrMatrix) string {
	t.Helper()
	size := len(c)
	version := (size - 17) / 4
	if version < 1 || version > 6 {
		t.Fatalf("version %d out of the supported range 1-6", version)
	}

	// Function modules: finders with their separators and the format strip,
	// timing, the alignment pattern (v2+), the dark module.
	funcMod := make([][]bool, size)
	for i := range funcMod {
		funcMod[i] = make([]bool, size)
	}
	mark := func(y0, y1, x0, x1 int) {
		for y := max(0, y0); y <= min(size-1, y1); y++ {
			for x := max(0, x0); x <= min(size-1, x1); x++ {
				funcMod[y][x] = true
			}
		}
	}
	mark(0, 8, 0, 8)
	mark(0, 8, size-8, size-1)
	mark(size-8, size-1, 0, 8)
	mark(6, 6, 0, size-1)
	mark(0, size-1, 6, 6)
	if version >= 2 {
		mark(size-9, size-5, size-9, size-5)
	}

	// Format information: 15 bits around the top-left finder, XORed with
	// 0x5412. Bits 14..13 are the error correction level (M = 00), 12..10 the
	// mask, 9..0 the BCH remainder.
	fmtBits := uint32(0)
	for i := 0; i < 15; i++ {
		var y, x int
		switch {
		case i < 6:
			y, x = i, 8
		case i < 8:
			y, x = i+1, 8
		case i < 9:
			y, x = 8, 7
		default:
			y, x = 8, 14-i
		}
		if c[y][x] {
			fmtBits |= 1 << uint(i)
		}
	}
	fmtBits ^= 0x5412
	rem := fmtBits
	for i := 14; i >= 10; i-- {
		if rem&(1<<uint(i)) != 0 {
			rem ^= 0x537 << uint(i-10)
		}
	}
	if rem != 0 {
		t.Fatalf("format info %#x is not a valid BCH(15,5) code", fmtBits)
	}
	if level := (fmtBits >> 13) & 3; level != 0 {
		t.Fatalf("format info says level %d, want M (00)", level)
	}
	mask := int((fmtBits >> 10) & 7)
	masks := []func(y, x int) bool{
		func(y, x int) bool { return (y+x)%2 == 0 },
		func(y, x int) bool { return y%2 == 0 },
		func(y, x int) bool { return x%3 == 0 },
		func(y, x int) bool { return (y+x)%3 == 0 },
		func(y, x int) bool { return (y/2+x/3)%2 == 0 },
		func(y, x int) bool { return y*x%2+y*x%3 == 0 },
		func(y, x int) bool { return (y*x%2+y*x%3)%2 == 0 },
		func(y, x int) bool { return (y*x%3+(y+x)%2)%2 == 0 },
	}
	invert := masks[mask]

	// Read the data modules in the two-column zigzag from the right, up then
	// down, skipping the vertical timing column.
	var bits []bool
	read := func(y, x int) {
		if x < 0 || x >= size || funcMod[y][x] {
			return
		}
		b := c[y][x]
		if invert(y, x) {
			b = !b
		}
		bits = append(bits, b)
	}
	for x := size; x > 0; {
		for y := size - 1; y >= 0; y-- {
			read(y, x-1)
			read(y, x-2)
		}
		x -= 2
		if x == 7 {
			x--
		}
		for y := 0; y < size; y++ {
			read(y, x-1)
			read(y, x-2)
		}
		x -= 2
	}

	// Codewords at level M for versions 1-6: total bytes, blocks and data
	// bytes per block (ISO/IEC 18004 table 9).
	type layout struct{ total, blocks, data int }
	layouts := map[int]layout{
		1: {26, 1, 16},
		2: {44, 1, 28},
		3: {70, 1, 44},
		4: {100, 2, 32},
		5: {134, 2, 43},
		6: {172, 4, 27},
	}
	lay := layouts[version]
	if len(bits) < lay.total*8 {
		t.Fatalf("QR carries %d bits, want at least %d", len(bits), lay.total*8)
	}
	words := make([]byte, lay.total)
	for i := 0; i < lay.total; i++ {
		var w byte
		for j := 0; j < 8; j++ {
			w <<= 1
			if bits[i*8+j] {
				w |= 1
			}
		}
		words[i] = w
	}
	// Undo the block interleaving: the data codewords were written round-robin
	// across the blocks (byte 0 of each block, then byte 1, ...); the message
	// is the blocks' data laid out one after another.
	dataTotal := lay.blocks * lay.data
	stream := words[:dataTotal]
	data := make([]byte, 0, dataTotal)
	for b := 0; b < lay.blocks; b++ {
		for j := 0; j < lay.data; j++ {
			data = append(data, stream[j*lay.blocks+b])
		}
	}

	// Parse the mode segments: numeric, alphanumeric and byte.
	db := bitReader{bits: boolsOf(data)}
	var out strings.Builder
	for {
		mode, ok := db.read(4)
		if !ok || mode == 0 {
			break
		}
		switch mode {
		case 1: // numeric
			count, ok := db.read(numCountLen(version))
			if !ok {
				t.Fatal("numeric count cut short")
			}
			for i := 0; i < count; {
				left := count - i
				switch {
				case left >= 3:
					v, ok := db.read(10)
					if !ok || v > 999 {
						t.Fatalf("numeric group %d out of range", v)
					}
					out.WriteByte(byte('0' + v/100))
					out.WriteByte(byte('0' + v/10%10))
					out.WriteByte(byte('0' + v%10))
					i += 3
				case left == 2:
					v, ok := db.read(7)
					if !ok || v > 99 {
						t.Fatalf("numeric group %d out of range", v)
					}
					out.WriteByte(byte('0' + v/10))
					out.WriteByte(byte('0' + v%10))
					i += 2
				default:
					v, ok := db.read(4)
					if !ok || v > 9 {
						t.Fatalf("numeric digit %d out of range", v)
					}
					out.WriteByte(byte('0' + v))
					i++
				}
			}
		case 2: // alphanumeric
			const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:"
			count, ok := db.read(alphaCountLen(version))
			if !ok {
				t.Fatal("alphanumeric count cut short")
			}
			for i := 0; i < count; {
				if count-i >= 2 {
					v, ok := db.read(11)
					if !ok || v >= 45*45 {
						t.Fatalf("alphanumeric pair %d out of range", v)
					}
					out.WriteByte(alphabet[v/45])
					out.WriteByte(alphabet[v%45])
					i += 2
				} else {
					v, ok := db.read(6)
					if !ok || v >= 45 {
						t.Fatalf("alphanumeric char %d out of range", v)
					}
					out.WriteByte(alphabet[v])
					i++
				}
			}
		case 4: // byte
			count, ok := db.read(byteCountLen(version))
			if !ok {
				t.Fatal("byte count cut short")
			}
			for i := 0; i < count; i++ {
				v, ok := db.read(8)
				if !ok {
					t.Fatal("byte segment cut short")
				}
				out.WriteByte(byte(v))
			}
		default:
			t.Fatalf("unsupported QR mode %d", mode)
		}
	}
	return out.String()
}

func numCountLen(v int) int   { return []int{10, 12, 14}[v/10] }
func alphaCountLen(v int) int { return []int{9, 11, 13}[v/10] }
func byteCountLen(v int) int  { return []int{8, 16, 16}[v/10] }

// bitReader reads big-endian bit fields out of data codewords.
type bitReader struct {
	bits []bool
	at   int
}

func (b *bitReader) read(n int) (int, bool) {
	if b.at+n > len(b.bits) {
		return 0, false
	}
	v := 0
	for i := 0; i < n; i++ {
		v <<= 1
		if b.bits[b.at+i] {
			v |= 1
		}
	}
	b.at += n
	return v, true
}

func boolsOf(words []byte) []bool {
	out := make([]bool, 0, len(words)*8)
	for _, w := range words {
		for j := 7; j >= 0; j-- {
			out = append(out, w&(1<<uint(j)) != 0)
		}
	}
	return out
}

// --- the tests -------------------------------------------------------------

func TestQRBlockRoundTrip(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	defer lipgloss.SetColorProfile(before)
	urls := []string{
		"https://mac.tailnet.ts.net",
		"https://bstar-macbook-air.tail1234.ts.net",
		"https://a-much-longer-machine-name-for-tests.tail9876.ts.net",
	}
	for _, url := range urls {
		lines, ok := qrBlock(url, 100)
		if !ok {
			t.Fatalf("qrBlock(%q, 100) = not ok", url)
		}
		m := parseQRBlock(t, lines)
		got := decodeQR(t, m.code(t))
		if got != url {
			t.Fatalf("decoded %q, want %q", got, url)
		}
		if len(got) == 6 && strings.IndexFunc(got, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
			t.Fatalf("decoded text %q looks like a pairing code", got)
		}
		// The matrix equals what rsc.io/qr encodes at level M. The independent
		// decoder above proves the bits say the URL; this also proves the quiet
		// zone and the row pairing lost nothing.
		code, err := qr.Encode(url, qr.M)
		if err != nil {
			t.Fatal(err)
		}
		c := m.code(t)
		for y := 0; y < code.Size; y++ {
			for x := 0; x < code.Size; x++ {
				if c[y][x] != code.Black(x, y) {
					t.Fatalf("module (%d,%d) differs from rsc.io/qr's encoding for %q", x, y, url)
				}
			}
		}
	}
}

func TestQRBlockQuietZoneAndReverseVideo(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(before)
	m := testModel()
	defer m.applyTheme("dark")
	m.applyTheme("dark")
	if colBack == "" || colText == "" {
		t.Fatalf("dark theme left colBack=%q colText=%q", colBack, colText)
	}
	url := "https://mac.tailnet.ts.net"
	lines, ok := qrBlock(url, 100)
	if !ok {
		t.Fatal("qrBlock not ok at width 100")
	}
	plain := parseQRBlock(t, lines)
	n := len(plain)
	// 4-module quiet zone on all four sides: the outer 4 columns and the
	// outer 2 line-pairs (4 module rows) are light.
	for y := 0; y < 4; y++ {
		for x := 0; x < n; x++ {
			if plain[y][x] || plain[n-1-y][x] {
				t.Fatalf("quiet zone row %d is not light at x=%d", y, x)
			}
		}
	}
	for y := 0; y < n; y++ {
		for x := 0; x < 4; x++ {
			if plain[y][x] || plain[y][n-1-x] {
				t.Fatalf("quiet zone column %d is not light at y=%d", x, y)
			}
		}
	}
	// Reverse video: the modules are drawn in the ground colour (colBack,
	// #0B0C14 in dark) and the card in the text colour (colText, #EDEEF7).
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "38;2;11;12;20") {
		t.Fatalf("the modules are not drawn in the dark ground colour #0B0C14 (colBack)")
	}
	if !strings.Contains(joined, "48;2;237;238;247") {
		t.Fatalf("the card is not drawn in the dark text colour #EDEEF7 (colText)")
	}
	for i, line := range lines {
		if !qrLineRunes(line) {
			t.Fatalf("line %d has something besides half-blocks: %q", i, ansi.Strip(line))
		}
	}
}

func TestQRBlockTooNarrow(t *testing.T) {
	url := "https://mac.tailnet.ts.net"
	code, err := qr.Encode(url, qr.M)
	if err != nil {
		t.Fatal(err)
	}
	n := code.Size + 8
	if lines, ok := qrBlock(url, 20); ok || lines != nil {
		t.Fatalf("qrBlock at width 20 = ok(%v), want not ok and no lines (needs %d)", ok, n+4)
	}
	if lines, ok := qrBlock(url, n+3); ok || lines != nil {
		t.Fatalf("qrBlock at width n+3 = ok(%v), want not ok (needs n+4 = %d)", ok, n+4)
	}
	lines, ok := qrBlock(url, n+4)
	if !ok {
		t.Fatalf("qrBlock at width n+4 = %d is not ok", n+4)
	}
	if got := len([]rune(ansi.Strip(lines[0]))); got != n {
		t.Fatalf("qrBlock line width = %d, want n = %d", got, n)
	}
	if want := (n + 1) / 2; len(lines) != want {
		t.Fatalf("qrBlock has %d lines, want %d (two module rows per line)", len(lines), want)
	}
}

// TestRemoteCardQRIsAddressOnly: the first-time card's QR block decodes to
// the address alone; the pairing code appears only on its own line.
func TestRemoteCardQRIsAddressOnly(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	defer lipgloss.SetColorProfile(before)
	url, code := "https://machine.tailnet.ts.net", "482913"
	_, body := remoteCard(remoteLink{URL: url, Code: code, Paired: false, Mode: "ready"}, "http://127.0.0.1:8790", 100)
	lines := strings.Split(body, "\n")
	qi := -1
	for i, line := range lines {
		if line == qrSentinel {
			qi = i
			break
		}
	}
	if qi < 0 {
		t.Fatalf("card has no QR sentinel:\n%s", body)
	}
	end := qi + 1
	for end < len(lines) && qrLineRunes(lines[end]) {
		end++
	}
	decoded := decodeQR(t, parseQRBlock(t, lines[qi+1:end]).code(t))
	if decoded != url {
		t.Fatalf("the QR decodes to %q, want the address %q only", decoded, url)
	}
	if strings.Contains(decoded, code) {
		t.Fatalf("the QR carries the pairing code %q", code)
	}
	var pairingLines int
	for i, line := range lines {
		has := strings.Contains(line, code)
		if i > qi && i < end && has {
			t.Fatalf("QR line %d carries the pairing code", i)
		}
		if has {
			pairingLines++
			if !strings.HasPrefix(line, "Pairing code: "+code+"   (works once, expires in 10 minutes)") {
				t.Fatalf("the code appears on an unexpected line: %q", line)
			}
		}
	}
	if pairingLines != 1 {
		t.Fatalf("the code appears on %d lines, want exactly 1 (the Pairing code line)", pairingLines)
	}
}

// TestT1States walks every state of the /remote-control guide card.
func TestT1States(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	defer lipgloss.SetColorProfile(before)
	local := "http://127.0.0.1:8790"

	t.Run("ready first time", func(t *testing.T) {
		title, body := remoteCard(remoteLink{URL: "https://mac.tail.ts.net", Code: "123456", Paired: false, Mode: "ready"}, local, 100)
		if title != "Nod · phone remote is on" {
			t.Fatalf("title = %q", title)
		}
		lines := t1Lines(body)
		wantStart := []string{
			"Your Mr. Code session on your phone. Keep Mr. Code open on this computer.",
			"",
			"Scan this with your phone camera:",
			qrSentinel,
		}
		for i, want := range wantStart {
			if i >= len(lines) || lines[i] != want {
				t.Fatalf("line %d = %q, want %q", i, lines[i], want)
			}
		}
		order := []string{
			"Your Mr. Code session on your phone. Keep Mr. Code open on this computer.",
			"Scan this with your phone camera:",
			qrSentinel,
			"Or type it: https://mac.tail.ts.net",
			"Pairing code: 123456   (works once, expires in 10 minutes)",
			"Best: add the page to your Home Screen first (iPhone: Share → Add to Home Screen;",
			"Android: ⋮ → Add to Home screen), open it from there and type the code. It stays paired.",
			"Only your paired phones can see or answer. Stop it with /remote-control off.",
		}
		at := 0
		for _, want := range order {
			found := false
			for at < len(lines) {
				if lines[at] == want {
					found = true
					at++
					break
				}
				at++
			}
			if !found {
				t.Fatalf("missing %q in order (after line %d):\n%s", want, at, body)
			}
		}
	})

	t.Run("linked", func(t *testing.T) {
		title, body := remoteCard(remoteLink{URL: "https://mac.tail.ts.net", Paired: true, Mode: "ready"}, local, 100)
		if title != "Nod · phone linked" {
			t.Fatalf("title = %q", title)
		}
		lines := t1Lines(body)
		if lines[0] != "This window is on your phone now: tap ☰ there to switch sessions." || lines[2] != "Address: https://mac.tail.ts.net" || strings.Contains(body, qrSentinel) {
			t.Fatalf("linked card head = %q, want the joined line and the address, no QR", lines[:min(3, len(lines))])
		}
		if lines[len(lines)-2] != "" || lines[len(lines)-1] != "Take this window off: /remote-control off · Forget every phone: /remote-control unlink" {
			t.Fatalf("linked card tail = %q", lines[max(0, len(lines)-2):])
		}
		if strings.Contains(body, "Pairing code") {
			t.Fatalf("linked card shows a pairing code:\n%s", body)
		}
	})

	t.Run("missing Tailscale", func(t *testing.T) {
		title, body := remoteCard(remoteLink{URL: "", Code: "123456", Paired: false, Mode: "missing"}, local, 100)
		if title != "Nod · phone remote needs Tailscale" {
			t.Fatalf("title = %q", title)
		}
		want := []string{
			"Your Mr. Code session on your phone needs a way for the phone to reach this computer.",
			"",
			"1. Install Tailscale (free): https://tailscale.com/download",
			"2. Sign in on this computer, then type /remote-control again.",
			"",
			"On this computer only (not from a phone): http://127.0.0.1:8790",
			"Stop it with /remote-control off.",
		}
		lines := t1Lines(body)
		if len(lines) != len(want) {
			t.Fatalf("lines = %q, want %q", lines, want)
		}
		for i := range want {
			if lines[i] != want[i] {
				t.Fatalf("line %d = %q, want %q", i, lines[i], want[i])
			}
		}
		if strings.Contains(body, qrSentinel) || strings.Contains(body, "Pairing code") || strings.Contains(body, "█") || strings.Contains(body, "▄") || strings.Contains(body, "▀") {
			t.Fatalf("missing-Tailscale card has a QR or a code:\n%s", body)
		}
	})

	t.Run("missing Tailscale, linked before", func(t *testing.T) {
		title, body := remoteCard(remoteLink{URL: "", Paired: true, Mode: "missing"}, local, 100)
		if title != "Nod · phone remote needs Tailscale" {
			t.Fatalf("title = %q", title)
		}
		lines := t1Lines(body)
		wantLinked := "Your phone was linked before — after Tailscale is on, type /remote-control again and open the same address."
		i := -1
		for k, line := range lines {
			if line == wantLinked {
				i = k
			}
		}
		if i < 0 {
			t.Fatalf("linked-before line missing:\n%s", body)
		}
		if lines[len(lines)-1] != "Stop it with /remote-control off." {
			t.Fatalf("last line = %q", lines[len(lines)-1])
		}
		if strings.Contains(body, qrSentinel) || strings.Contains(body, "Pairing code") {
			t.Fatalf("missing card carries a QR or code:\n%s", body)
		}
		_, plain := remoteCard(remoteLink{URL: "", Paired: false, Mode: "missing"}, local, 100)
		if strings.Contains(plain, "Your phone was linked before") {
			t.Fatalf("linked-before line shown when no phone is paired:\n%s", plain)
		}
	})

	t.Run("funnel off", func(t *testing.T) {
		reason := "tailscale funnel --bg 8790: exit status 1: Tailscale is stopped"
		title, body := remoteCard(remoteLink{URL: "", Code: "123456", Paired: false, Mode: "funnel_failed", Reason: reason}, local, 100)
		if title != "Nod · phone remote needs Funnel on" {
			t.Fatalf("title = %q", title)
		}
		want := []string{
			"Tailscale is installed, but Funnel is off: " + reason,
			"",
			"1. Open Tailscale on this computer, or run: tailscale funnel 8790",
			"2. Turn Funnel on, then type /remote-control again.",
		}
		lines := t1Lines(body)
		if len(lines) != len(want) {
			t.Fatalf("lines = %q, want %q", lines, want)
		}
		for i := range want {
			if lines[i] != want[i] {
				t.Fatalf("line %d = %q, want %q", i, lines[i], want[i])
			}
		}
		if strings.Contains(body, qrSentinel) || strings.Contains(body, "Pairing code") || strings.Contains(body, "█") {
			t.Fatalf("Funnel card has a QR or code:\n%s", body)
		}
		_, empty := remoteCard(remoteLink{Mode: "funnel_failed", Reason: ""}, "http://127.0.0.1:18790", 100)
		if !strings.Contains(empty, "Tailscale did not say why") || !strings.Contains(empty, "tailscale funnel 18790") {
			t.Fatalf("empty reason or the port was mishandled:\n%s", empty)
		}
		_, multi := remoteCard(remoteLink{Mode: "funnel_failed", Reason: "line one\nline two   spaced"}, local, 100)
		if !strings.Contains(multi, "Tailscale is installed, but Funnel is off: line one line two spaced") {
			t.Fatalf("multi-line reason not collapsed:\n%s", multi)
		}
	})

	t.Run("too narrow", func(t *testing.T) {
		title, body := remoteCard(remoteLink{URL: "https://mac.tail.ts.net", Code: "123456", Paired: false, Mode: "ready"}, local, 20)
		if title != "Nod · phone remote is on" {
			t.Fatalf("title = %q", title)
		}
		lines := t1Lines(body)
		for _, line := range lines {
			if line == qrSentinel || (qrLineRunes(line) && strings.TrimSpace(line) != "") {
				t.Fatalf("too-narrow card carries a QR line: %q", line)
			}
		}
		want := []string{
			"Your Mr. Code session on your phone. Keep Mr. Code open on this computer.",
			"",
			"Scan this with your phone camera:",
			"Terminal too narrow for the QR — widen the window and type /remote-control again.",
			"",
			"Or type it: https://mac.tail.ts.net",
			"Pairing code: 123456   (works once, expires in 10 minutes)",
			"",
			"Best: add the page to your Home Screen first (iPhone: Share → Add to Home Screen;",
			"Android: ⋮ → Add to Home screen), open it from there and type the code. It stays paired.",
			"",
			"Only your paired phones can see or answer. Stop it with /remote-control off.",
		}
		if len(lines) != len(want) {
			t.Fatalf("too-narrow card lines = %q, want %q", lines, want)
		}
		for i := range want {
			if lines[i] != want[i] {
				t.Fatalf("line %d = %q, want %q", i, lines[i], want[i])
			}
		}
		_, linked := remoteCard(remoteLink{URL: "https://mac.tail.ts.net", Paired: true, Mode: "ready"}, local, 0)
		if strings.Contains(linked, "too narrow") || strings.Contains(linked, qrSentinel) {
			t.Fatalf("a linked card needs no QR, so never a too-narrow line:\n%s", linked)
		}
	})
}

// TestNoticeWithQRRendersLiterally: a notice body with a QR block reaches the
// transcript verbatim - the QR lines whole, the sentinel hidden, the words
// around them in order.
func TestNoticeWithQRRendersLiterally(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	defer lipgloss.SetColorProfile(before)
	url := "https://mac.tail.ts.net"
	qrl, ok := qrBlock(url, 100)
	if !ok {
		t.Fatal("qrBlock not ok")
	}
	m := testModel()
	m.width, m.height = 100, 40
	bodyLines := []string{
		"Before the code: *not italic* and a word.",
		"",
		"Scan this with your phone camera:",
		qrSentinel,
	}
	bodyLines = append(bodyLines, qrl...)
	bodyLines = append(bodyLines, "", "After the code: Or type it: "+url, "Only your paired phones can see or answer. Stop it with /remote-control off.")
	m.addBlock("notice", "Nod · phone remote is on", strings.Join(bodyLines, "\n"))
	rendered := m.transcript
	if strings.Contains(rendered, qrSentinel) {
		t.Fatalf("the sentinel line shows in the transcript:\n%s", rendered)
	}
	plain := ansi.Strip(rendered)
	if !strings.Contains(plain, "Before the code: *not italic* and a word.") {
		t.Fatalf("markdown was applied to a QR notice:\n%s", plain)
	}
	for i, line := range qrl {
		if !strings.Contains(rendered, "    "+line+"\n") && !strings.HasSuffix(rendered, "    "+line) {
			t.Fatalf("QR line %d is not rendered whole and verbatim:\n%s", i, plain)
		}
	}
	atBefore := strings.Index(plain, "Before the code:")
	atQR := strings.Index(plain, ansi.Strip(qrl[0]))
	atAfter := strings.Index(plain, "After the code:")
	if !(atBefore >= 0 && atQR > atBefore && atAfter > atQR) {
		t.Fatalf("order wrong: before=%d qr=%d after=%d", atBefore, atQR, atAfter)
	}
	if !strings.Contains(plain, "Only your paired phones can see or answer. Stop it with /remote-control off.") {
		t.Fatalf("the line after the QR block is missing:\n%s", plain)
	}
	// A plain notice is still markdown-rendered as before.
	m2 := testModel()
	m2.width = 100
	m2.addBlock("notice", "Tip", "*stars* around a word")
	if strings.Contains(m2.transcript, "*stars*") {
		t.Fatalf("a notice without a QR block should still render markdown: %q", m2.transcript)
	}
}

// TestCardViewKeepsQRWhole: in card mode the QR block stays on its own lines
// (never wrapped, whatever page it falls on), the sentinel is hidden, and the
// words before and after it are kept.
func TestCardViewKeepsQRWhole(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	defer lipgloss.SetColorProfile(before)
	url := "https://mac.tail.ts.net"
	qrl, ok := qrBlock(url, 100)
	if !ok {
		t.Fatal("qrBlock not ok")
	}
	m := testModel()
	m.width, m.height = 100, 40
	m.cardMode, m.busy = true, true
	bodyLines := []string{
		"Your Mr. Code session on your phone. Keep Mr. Code open on this computer.",
		"",
		"Scan this with your phone camera:",
		qrSentinel,
	}
	bodyLines = append(bodyLines, qrl...)
	bodyLines = append(bodyLines, "", "Or type it: "+url)
	m.addBlock("notice", "Nod · phone remote is on", strings.Join(bodyLines, "\n"))
	if m.infoCard == nil {
		t.Fatal("card mode did not open the info card")
	}
	// Walk every page the card shows (PgUp/PgDn moves the offset).
	var plain strings.Builder
	last := -1
	for page := 0; page < 100; page++ {
		view := strings.Join(m.cardView(m.width), "\n")
		plain.WriteString(ansi.Strip(view))
		plain.WriteString("\n")
		if m.infoCard.offset == last {
			break // the last page: the offset no longer moves
		}
		last = m.infoCard.offset
		m.infoCard.offset++
	}
	text := plain.String()
	if strings.Contains(text, qrSentinel) {
		t.Fatalf("the sentinel line shows in the card:\n%s", text)
	}
	for i, line := range qrl {
		if !strings.Contains(text, ansi.Strip(line)) {
			t.Fatalf("QR line %d is missing or wrapped in the card:\n%s", i, text)
		}
	}
	for _, want := range []string{"Your Mr. Code session on your phone.", "Scan this with your phone camera:", "Or type it: " + url} {
		if !strings.Contains(text, want) {
			t.Fatalf("card lacks %q:\n%s", want, text)
		}
	}
}
