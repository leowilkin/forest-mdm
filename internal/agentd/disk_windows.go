//go:build windows

package agentd

import "golang.org/x/sys/windows"

// diskUsage returns the size and the free space of the volume holding path.
func diskUsage(path string) (total, free int64) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0
	}
	var avail, size, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &size, &totalFree); err != nil {
		return 0, 0
	}
	return int64(size), int64(avail)
}
