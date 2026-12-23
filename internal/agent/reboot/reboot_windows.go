//go:build windows

package reboot

import (
	"context"
	"fmt"
	"os/exec"

	"golang.org/x/sys/windows/registry"
)

// pendingMarkers are registry keys/values that indicate a reboot is pending.
// Any of them present/true means the OS wants a reboot.
var pendingMarkers = []struct {
	path string
	name string
}{
	{`SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired`, ""},
	{`SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending`, ""},
	{`SYSTEM\CurrentControlSet\Control\Session Manager`, "PendingFileRenameOperations"},
}

// newPlatformDetector returns the Windows registry-based detector.
func newPlatformDetector() Detector {
	return &windowsDetector{}
}

// windowsDetector reads the registry markers.
type windowsDetector struct{}

// Pending reports whether any reboot marker is set.
func (d *windowsDetector) Pending(ctx context.Context) (bool, error) {
	for _, m := range pendingMarkers {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, m.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if m.name == "" {
			// A marker keyed only by path is the signal by its existence.
			k.Close()
			return true, nil
		}
		val, _, err := k.GetStringValue(m.name)
		if err == nil && val != "" {
			k.Close()
			return true, nil
		}
		if dword, _, dErr := k.GetIntegerValue(m.name); dErr == nil && dword != 0 {
			k.Close()
			return true, nil
		}
		k.Close()
	}
	return false, nil
}

// trigger reboots the machine after a short delay so the agent's final report
// can be flushed.
func trigger(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "shutdown", "/r", "/t", "5", "/c", "dsc-agent: applying reboot policy")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("reboot: shutdown: %w", err)
	}
	return nil
}

// resume marks the run as resumable after reboot. The engine persists the resume
// flag into state before the reboot; on Windows no extra marker is needed.
func resume(ctx context.Context) error {
	return nil
}
