package version

import (
	"runtime"
	"testing"
)

func testOnlyReleaseWithPackages() ghRelease {
	osName := runtime.GOOS
	raw := "dogego-" + osName + "-" + runtime.GOARCH
	if osName == "windows" {
		raw += ".exe"
	}
	names := []string{
		"DogeGo-0.2.0-Setup-x64.exe",
		"DogeGo-0.2.0-" + osName + "-" + runtime.GOARCH + ".dmg",
		"dogego_0.2.0_" + runtime.GOARCH + "_" + osName + ".deb",
		"dogego-0.2.0-" + osName + "-" + runtime.GOARCH + ".rpm",
		"DogeGo-0.2.0-" + osName + "-" + runtime.GOARCH + ".AppImage",
		"dogego-" + osName + "-" + runtime.GOARCH + ".tar.gz",
		"manifest-" + osName + "-" + runtime.GOARCH + ".json",
		raw,
		raw + ".sha256",
	}
	var rel ghRelease
	for _, n := range names {
		rel.Assets = append(rel.Assets, struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		}{Name: n, BrowserDownloadURL: "https://example.com/" + n})
	}
	return rel
}

func TestPickReleaseAssetSkipsInstallersAndPackages(t *testing.T) {
	rel := testOnlyReleaseWithPackages()
	name, _ := pickReleaseAsset(rel)
	want := "dogego-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		want += ".exe"
	}
	if name != want {
		t.Fatalf("picked %q, want raw binary %q", name, want)
	}
}

func TestPickSetupAssetFindsWindowsInstaller(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("setup asset is x64 only")
	}
	name, _ := pickSetupAsset(testOnlyReleaseWithPackages())
	if name != "DogeGo-0.2.0-Setup-x64.exe" {
		t.Fatalf("setup asset %q", name)
	}
}

func TestIsSetupInstaller(t *testing.T) {
	for in, want := range map[string]bool{
		`C:\data\updates\dogego-0.2.0-setup.exe`:         true,
		"https://example.com/DogeGo-0.2.0-Setup-x64.exe": true,
		`C:\data\updates\dogego-0.2.0.exe`:               false,
		"/usr/bin/dogego":                                false,
	} {
		if got := IsSetupInstaller(in); got != want {
			t.Fatalf("IsSetupInstaller(%q)=%v want %v", in, got, want)
		}
	}
}
