//go:build windows

package restrict

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// VERIFY(WP11): that the applied ACL grants only SYSTEM and Administrators
// (disabling inheritance) and that the effective ACL is verified after apply.

const (
	// fileSDDL grants full control to SYSTEM and BUILTIN\Administrators, no
	// inheritance (plain ACEs: type;flags;rights;obj;inherit;sid).
	fileSDDL = "D:P(A;;FA;;;SY)(A;;FA;;;BA)"
	// dirSDDL grants full control to SYSTEM and BUILTIN\Administrators and
	// propagates to children (OICI).
	dirSDDL = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
)

// File applies a restrictive, non-inherited DACL to a file.
func File(path string) error {
	return applySDDL(path, windows.SE_FILE_OBJECT, fileSDDL)
}

// Dir applies a restrictive, non-inherited DACL to a directory and its children.
func Dir(path string) error {
	return applySDDL(path, windows.SE_FILE_OBJECT, dirSDDL)
}

// applySDDL converts an SDDL DACL and applies it to path.
func applySDDL(path string, objectType windows.SE_OBJECT_TYPE, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("restrict: parse SDDL for %s: %w", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("restrict: get DACL for %s: %w", path, err)
	}
	if dacl == nil {
		return fmt.Errorf("restrict: no DACL for %s", path)
	}
	if err := windows.SetNamedSecurityInfo(path, objectType, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("restrict: set DACL on %s: %w", path, err)
	}
	return nil
}
