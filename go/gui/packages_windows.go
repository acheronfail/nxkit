package gui

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/TheTitanrain/w32"
)

func nativeOpenPackages() ([]string, error) {
	buf := make([]uint16, 65536)
	filter := utf16.Encode([]rune("Switch packages\x00*.nsp;*.nsz;*.xci;*.xcz;*.00;00\x00\x00"))
	title, _ := syscall.UTF16PtrFromString("Add games and updates")
	dlg := w32.OPENFILENAME{File: &buf[0], MaxFile: uint32(len(buf)), Filter: &filter[0], Title: title,
		Flags: w32.OFN_EXPLORER | w32.OFN_ALLOWMULTISELECT | w32.OFN_FILEMUSTEXIST | w32.OFN_NOCHANGEDIR}
	dlg.StructSize = uint32(unsafe.Sizeof(dlg))
	if !w32.GetOpenFileName(&dlg) {
		if code := w32.CommDlgExtendedError(); code != 0 {
			return nil, fmt.Errorf("could not select files (Windows error %d)", code)
		}
		return nil, nil
	}
	// Explorer returns either one full path or a directory followed by names.
	var entries []string
	start := 0
	for i, c := range buf {
		if c != 0 {
			continue
		}
		if i == start {
			break
		}
		entries = append(entries, string(utf16.Decode(buf[start:i])))
		start = i + 1
	}
	if len(entries) < 2 {
		return entries, nil
	}
	for i := 1; i < len(entries); i++ {
		entries[i] = filepath.Join(entries[0], entries[i])
	}
	return entries[1:], nil
}
