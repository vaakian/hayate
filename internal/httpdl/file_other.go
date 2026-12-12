//go:build !darwin

package httpdl

import "os"

func preallocate(f *os.File, size int64) error { return f.Truncate(size) }

func quarantine(string) {}

func freeBytes(string) (int64, bool) { return 0, false }
