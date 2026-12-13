//go:build windows

package autostart

import (
	"fmt"
	"os/exec"
	"strings"

	"golang.org/x/sys/windows/registry"

	"dogego/childproc"
)

const (
	taskName      = "DogeGo Node"
	runValueName  = "DogeGo"
	runKeyPath    = `Software\Microsoft\Windows\CurrentVersion\Run`
)

func platformName() string { return "windows" }

func quoteCmdArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// windowsLaunchCommand starts dogego.exe directly with -conf. Wrapping it in
// cmd.exe (to set DOGECOINCONF) opened a console window at every sign-in.
func windowsLaunchCommand(opts Options) string {
	argv := nodeArgv(opts)
	parts := []string{quoteCmdArg(opts.ExePath), quoteCmdArg(argv[0]), "-conf", quoteCmdArg(opts.ConfPath)}
	for _, a := range argv[1:] {
		parts = append(parts, quoteCmdArg(a))
	}
	return strings.Join(parts, " ")
}

func schtasks(args ...string) *exec.Cmd {
	return childproc.HideWindow(exec.Command("schtasks", args...))
}

func applySchtasks(opts Options) error {
	tr := windowsLaunchCommand(opts)
	// /IT = interactive only (current user session). /RL LIMITED avoids highest privileges.
	// ONLOGON still often needs elevation; callers fall back to HKCU Run on Access Denied.
	cmd := schtasks("/Create",
		"/TN", taskName,
		"/TR", tr,
		"/SC", "ONLOGON",
		"/F",
		"/RL", "LIMITED",
		"/IT",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks create: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func applyRunKey(opts Options) error {
	cmdLine := windowsLaunchCommand(opts)
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("registry Run key: %w", err)
	}
	defer key.Close()
	if err := key.SetStringValue(runValueName, cmdLine); err != nil {
		return fmt.Errorf("registry Run value: %w", err)
	}
	return nil
}

func applyPlatform(opts Options) error {
	if err := applySchtasks(opts); err == nil {
		_ = removeRunKey() // prefer Task Scheduler when it works; drop stale Run entry
		return nil
	} else if !isAccessDenied(err) {
		// Unexpected schtasks failure: still try user Run key so login autostart works.
		if err2 := applyRunKey(opts); err2 == nil {
			return nil
		}
		return fmt.Errorf("autostart: %v", err)
	}
	// Access denied on schtasks is common without Administrator; HKCU Run needs no elevation.
	if err := applyRunKey(opts); err != nil {
		return fmt.Errorf("autostart: Task Scheduler access denied; Run-key fallback failed: %w", err)
	}
	return nil
}

func isAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "access is denied") || strings.Contains(s, "access denied")
}

func removeSchtasks() error {
	cmd := schtasks("/Delete", "/TN", taskName, "/F")
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if strings.Contains(strings.ToLower(text), "cannot find") ||
			strings.Contains(strings.ToLower(text), "does not exist") ||
			strings.Contains(strings.ToLower(text), "cannot find the file") {
			return nil
		}
		if isAccessDenied(err) {
			return nil // leave orphaned task; Run-key cleanup still proceeds
		}
		return fmt.Errorf("schtasks delete: %w (%s)", err, text)
	}
	return nil
}

func removeRunKey() error {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}
	defer key.Close()
	err = key.DeleteValue(runValueName)
	if err == nil || err == registry.ErrNotExist {
		return nil
	}
	return err
}

func removePlatform() error {
	var first error
	if err := removeSchtasks(); err != nil {
		first = err
	}
	if err := removeRunKey(); err != nil && first == nil {
		first = err
	}
	if first != nil {
		return fmt.Errorf("autostart: %w", first)
	}
	return nil
}

func statusSchtasks() bool {
	cmd := schtasks("/Query", "/TN", taskName, "/FO", "LIST")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), taskName)
}

func usesCmdWrapper(command string) bool {
	return strings.Contains(strings.ToLower(command), "cmd.exe /c")
}

func stalePlatform() bool {
	if key, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE); err == nil {
		v, _, err := key.GetStringValue(runValueName)
		key.Close()
		if err == nil && usesCmdWrapper(v) {
			return true
		}
	}
	out, err := schtasks("/Query", "/TN", taskName, "/V", "/FO", "LIST").CombinedOutput()
	return err == nil && usesCmdWrapper(string(out))
}

func statusRunKey() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	_, _, err = key.GetStringValue(runValueName)
	return err == nil
}

func statusPlatform() (installed bool, method, detail string) {
	if statusSchtasks() {
		return true, "Task Scheduler (ONLOGON)", "Runs at Windows sign-in"
	}
	if statusRunKey() {
		return true, "Startup (HKCU Run)", "Runs when this user signs in (no Administrator required)"
	}
	return false, "Task Scheduler or HKCU Run", ""
}