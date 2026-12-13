package extensions

import "testing"

func TestNormalizeCatalogSourceURL(t *testing.T) {
	got, err := NormalizeCatalogSourceURL("https://github.com/dogego-org/dogego/tree/main/core/extensions/catalog/")
	if err != nil {
		t.Fatal(err)
	}
	if got != DefaultCatalogURL {
		t.Fatalf("got %q want %q", got, DefaultCatalogURL)
	}
	mixed, err := NormalizeCatalogSourceURL("https://github.com/DogeGo-org/dogego/tree/main/core/extensions/catalog/")
	if err != nil || mixed != DefaultCatalogURL {
		t.Fatalf("mixed-case org: got %q err %v", mixed, err)
	}
	got2, err := NormalizeCatalogSourceURL(DefaultCatalogURL)
	if err != nil || got2 != DefaultCatalogURL {
		t.Fatalf("raw json: got %q err %v", got2, err)
	}
	retired := []string{
		"https://github.com/qlpqlp/dogego/tree/main/core/extensions/catalog/",
		"https://raw.githubusercontent.com/qlpqlp/dogego/main/core/extensions/catalog/catalog.json",
		"https://raw.githubusercontent.com/dogeorg/dogego/main/core/extensions/catalog/catalog.json",
		"https://raw.githubusercontent.com/dogecoinfoundation/dogego/main/core/extensions/catalog/catalog.json",
	}
	for _, u := range retired {
		got, err := NormalizeCatalogSourceURL(u)
		if err != nil || got != DefaultCatalogURL {
			t.Fatalf("%s -> %q err %v", u, got, err)
		}
	}
}
