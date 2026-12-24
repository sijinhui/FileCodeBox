//go:build linux

package service

import (
	"os"
	"syscall"
)

func extractLocalStatStamp(info os.FileInfo) localStatStamp {
	stamp := localStatStamp{
		size:        info.Size(),
		modTimeNano: info.ModTime().UTC().UnixNano(),
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat != nil {
		stamp.hasSys = true
		stamp.dev = uint64(stat.Dev)
		stamp.ino = uint64(stat.Ino)
		stamp.ctimeSec = int64(stat.Ctim.Sec)
		stamp.ctimeNsec = int64(stat.Ctim.Nsec)
	}
	return stamp
}

func currentFdStatStamp(file *os.File) (localStatStamp, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return localStatStamp{}, err
	}
	var stat syscall.Stat_t
	var fstatErr error
	if err := raw.Control(func(fd uintptr) {
		fstatErr = syscall.Fstat(int(fd), &stat)
	}); err != nil {
		return localStatStamp{}, err
	}
	if fstatErr != nil {
		return localStatStamp{}, fstatErr
	}
	return localStatStamp{
		size:        stat.Size,
		modTimeNano: int64(stat.Mtim.Sec)*1e9 + int64(stat.Mtim.Nsec),
		hasSys:      true,
		dev:         uint64(stat.Dev),
		ino:         uint64(stat.Ino),
		ctimeSec:    int64(stat.Ctim.Sec),
		ctimeNsec:   int64(stat.Ctim.Nsec),
	}, nil
}
