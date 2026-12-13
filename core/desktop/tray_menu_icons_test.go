package desktop

import "testing"

func TestTrayMenuIconsNonEmpty(t *testing.T) {
	kinds := []trayMenuGlyph{
		trayGlyphDashboard, trayGlyphConsole, trayGlyphSend, trayGlyphReceive,
		trayGlyphPeer, trayGlyphUpdates, trayGlyphDownload, trayGlyphInstall,
		trayGlyphGitHub, trayGlyphDismiss, trayGlyphQuit,
	}
	for _, k := range kinds {
		img := renderTrayMenuIcon(k)
		if img == nil {
			t.Fatalf("glyph %d nil image", k)
		}
		var painted int
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if img.RGBAAt(x, y).A > 0 {
					painted++
				}
			}
		}
		if painted < 20 {
			t.Fatalf("glyph %d (%s) too empty: %d pixels", k, trayMaterialIconFile(k), painted)
		}
		out := trayMenuIconBytes(k)
		if len(out) < 32 {
			t.Fatalf("glyph %d icon bytes too small: %d", k, len(out))
		}
	}
}
