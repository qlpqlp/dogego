//go:build windows

package autostart

import "testing"

func TestWindowsLaunchCommandRunsExeDirectly(t *testing.T) {
	cmd := windowsLaunchCommand(Options{
		ExePath:    `C:\Program Files\DogeGo\dogego.exe`,
		ConfPath:   `C:\dogedata\dogecoinconf.json`,
		DataDir:    `C:\dogedata`,
		Subcommand: "node",
		Tray:       true,
	})
	want := `"C:\Program Files\DogeGo\dogego.exe" node -conf C:\dogedata\dogecoinconf.json -nobrowser -tray -datadir C:\dogedata`
	if cmd != want {
		t.Fatalf("launch command:\n got %s\nwant %s", cmd, want)
	}
	if usesCmdWrapper(cmd) {
		t.Fatalf("launch command must not use cmd.exe: %s", cmd)
	}
}

func TestUsesCmdWrapperDetectsLegacyEntry(t *testing.T) {
	legacy := `cmd.exe /c set "DOGECOINCONF=C:\dogedata\dogecoinconf.json" && C:\dogego.exe node -nobrowser`
	if !usesCmdWrapper(legacy) {
		t.Fatal("legacy cmd.exe entry should be stale")
	}
}
