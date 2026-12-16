package main

// Rich previews for the Deliverables view: an HTML page as readable text,
// an image as half-block pixels. Both read the file without following
// links (the caller passes paths from walkDeliverables) and cap its size.

import (
	"fmt"
	"html"
	"image"
	_ "image/gif" // decoders for image.Decode
	_ "image/jpeg"
	_ "image/png"
	"os"
	"regexp"
	"strings"
)

const previewMaxBytes = 4 << 20

var (
	reDropBlock = regexp.MustCompile(`(?is)<(script|style|head|svg|noscript)\b.*?</(script|style|head|svg|noscript)\s*>`)
	reBreak     = regexp.MustCompile(`(?i)<\s*(br|/p|/div|/h[1-6]|/li|/tr|/section|/article|/header|/footer|/blockquote)\b[^>]*>`)
	reHeading   = regexp.MustCompile(`(?i)<\s*h[1-6]\b[^>]*>`)
	reItem      = regexp.MustCompile(`(?i)<\s*li\b[^>]*>`)
	reTag       = regexp.MustCompile(`(?s)<[^>]*>`)
	reTitle     = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reSpaces    = regexp.MustCompile(`[ \t\r\f\v]+`)
)

// htmlPreview renders an HTML file as text: the title, headings marked,
// list items bulleted, scripts and styles dropped, entities decoded.
func htmlPreview(path string, max int) []string {
	b, err := readCapped(path)
	if err != nil {
		return []string{"(cannot read: " + err.Error() + ")"}
	}
	src := string(b)
	out := []string{"HTML page · o opens it in the browser · d opens its folder", ""}
	if t := reTitle.FindStringSubmatch(src); t != nil {
		out = append(out, "▌ "+strings.TrimSpace(html.UnescapeString(reTag.ReplaceAllString(t[1], ""))), "")
	}
	s := reDropBlock.ReplaceAllString(src, "")
	s = reHeading.ReplaceAllString(s, "\n# ")
	s = reItem.ReplaceAllString(s, "\n• ")
	s = reBreak.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	blank := false
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimSpace(reSpaces.ReplaceAllString(ln, " "))
		if ln == "" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, ln)
		if len(out) >= max {
			break
		}
	}
	return out
}

// imagePreview renders an image in w×h cells with upper half blocks: two
// pixels per cell, truecolor foreground (top) and background (bottom).
func imagePreview(path string, w, h int) []string {
	f, err := os.Open(path)
	if err != nil {
		return []string{"(cannot read: " + err.Error() + ")"}
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() > previewMaxBytes*4 {
		return []string{"(image too large to preview: o opens it)"}
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return []string{"(image format not previewable: o opens it)"}
	}
	b := img.Bounds()
	iw, ih := b.Dx(), b.Dy()
	if iw == 0 || ih == 0 || w < 4 || h < 2 {
		return nil
	}
	// Fit keeping the aspect: one cell is one pixel wide, two tall.
	cw := w
	ch := ih * cw / iw / 2
	if ch > h {
		ch = h
		cw = iw * ch * 2 / ih
	}
	if cw < 1 || ch < 1 {
		return nil
	}
	px := func(x, y int) (uint32, uint32, uint32) {
		sx := b.Min.X + x*iw/cw
		sy := b.Min.Y + y*ih/(ch*2)
		r, g, bl, _ := img.At(sx, sy).RGBA()
		return r >> 8, g >> 8, bl >> 8
	}
	out := []string{"image " + fmt.Sprintf("%dx%d", iw, ih) + " · o opens it", ""}
	if noColor() {
		return append(out, "(colors off: o opens it)")
	}
	for y := 0; y < ch; y++ {
		var sb strings.Builder
		for x := 0; x < cw; x++ {
			r1, g1, b1 := px(x, y*2)
			r2, g2, b2 := px(x, y*2+1)
			fmt.Fprintf(&sb, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀", r1, g1, b1, r2, g2, b2)
		}
		sb.WriteString("\x1b[0m")
		out = append(out, sb.String())
	}
	return out
}

func readCapped(path string) ([]byte, error) { return readCappedN(path, previewMaxBytes) }

// readCappedN reads at most max bytes of a file.
func readCappedN(path string, max int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, max)
	n, err := f.Read(b)
	if n == 0 && err != nil {
		return nil, err
	}
	return b[:n], nil
}
