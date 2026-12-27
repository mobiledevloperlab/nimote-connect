package privatefile

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// OwnerEventSecurityDescriptor limits access to a synchronization event to its user.
func OwnerEventSecurityDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	return ownerSecurityDescriptor("", "GA")
}

func ownerSecurityDescriptor(flags, access string) (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;" + flags + ";" + access + ";;;" + user.User.Sid.String() + ")")
}

func Secure(path string, mode os.FileMode) error {
	var flags string
	if mode&0o100 != 0 {
		flags = "OICI"
	}
	descriptor, err := ownerSecurityDescriptor(flags, "FA")
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func IsPrivate(path string, info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 {
		return false
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			!(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid) {
			return false
		}
	}
	return true
}
