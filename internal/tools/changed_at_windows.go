package tools

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// changedAt has no answer here: Windows says it only of an open file.
func changedAt(os.FileInfo) int64 { return 0 }

// touchedAt is when the system last saw the file change, whatever its date
// says; 0 where the disk does not keep it.
func touchedAt(full string, _ os.FileInfo) int64 {
	name, err := windows.UTF16PtrFromString(full)
	if err != nil {
		return 0
	}
	file, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(file)
	var basic struct {
		Created, Read, Written, Changed int64
		Attributes                      uint32
	}
	if windows.GetFileInformationByHandleEx(file, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))) != nil || basic.Changed <= 0 {
		return 0
	}
	changed := windows.Filetime{LowDateTime: uint32(basic.Changed), HighDateTime: uint32(basic.Changed >> 32)}
	return changed.Nanoseconds()
}
