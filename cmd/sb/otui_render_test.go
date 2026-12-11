package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"scranton-branch-herdr/internal/hive"
)

func TestHTMLPreview(t *testing.T) {
	p := filepath.Join(t.TempDir(), "index.html")
	src := `<html><head><title>Feliz Navidad &amp; más</title><style>body{}</style></head>
<body><h1>Para ti</h1><p>Hola <b>amor</b></p><script>alert(1)</script><ul><li>uno</li><li>dos</li></ul></body></html>`
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(htmlPreview(p, 100), "\n")
	for _, want := range []string{"Feliz Navidad & más", "# Para ti", "Hola amor", "• uno", "• dos"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "alert") || strings.Contains(got, "body{}") {
		t.Fatalf("script/style leaked:\n%s", got)
	}
}

func TestImagePreviewAndAgentDeliverables(t *testing.T) {
	h, err := hive.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.AgentDir("webdev"), "christmas")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<p>hi</p>"), 0o644)
	_ = os.WriteFile(filepath.Join(h.AgentDir("webdev"), "memory.md"), []byte("x"), 0o644)
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < 64; i++ {
		img.Set(i%8, i/8, color.RGBA{200, 20, 20, 255})
	}
	f, _ := os.Create(filepath.Join(dir, "tree.png"))
	_ = png.Encode(f, img)
	f.Close()

	ds := loadDeliverables(h, 50)
	var rels []string
	for _, d := range ds {
		rels = append(rels, d.Rel)
	}
	all := strings.Join(rels, ",")
	if !strings.Contains(all, "webdev/christmas/index.html") || !strings.Contains(all, "webdev/christmas/tree.png") {
		t.Fatalf("agent deliverables missing: %s", all)
	}
	if strings.Contains(all, "memory.md") {
		t.Fatalf("sb file listed: %s", all)
	}
	lines := imagePreview(filepath.Join(dir, "tree.png"), 8, 4)
	if len(lines) < 3 || !strings.Contains(lines[2], "▀") {
		t.Fatalf("no pixels: %q", lines)
	}
}
