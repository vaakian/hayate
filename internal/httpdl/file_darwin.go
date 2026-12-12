package httpdl

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// preallocate reserves size bytes for f, so a full disk shows now and the
// file isn't fragmented; it falls back to a sparse file.
func preallocate(f *os.File, size int64) error {
	st := unix.Fstore_t{Flags: unix.F_ALLOCATEALL, Posmode: unix.F_PEOFPOSMODE, Length: size}
	if err := unix.FcntlFstore(f.Fd(), unix.F_PREALLOCATE, &st); err != nil {
		st.Flags = unix.F_ALLOCATECONTIG
		unix.FcntlFstore(f.Fd(), unix.F_PREALLOCATE, &st)
	}
	return f.Truncate(size)
}

// quarantine marks a downloaded file as browsers do, so Gatekeeper checks
// apps and disk images from the internet before they first open.
func quarantine(path string) {
	v := fmt.Sprintf("0081;%08x;Hayate;", time.Now().Unix())
	unix.Setxattr(path, "com.apple.quarantine", []byte(v), 0)
}

// freeBytes tells how much room is left on the volume of dir.
func freeBytes(dir string) (int64, bool) {
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return 0, false
	}
	return int64(s.Bavail) * int64(s.Bsize), true
}
