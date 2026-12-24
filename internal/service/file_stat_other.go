//go:build !linux

package service

import (
	"os"
	"reflect"
)

func extractLocalStatStamp(info os.FileInfo) localStatStamp {
	stamp := localStatStamp{
		size:        info.Size(),
		modTimeNano: info.ModTime().UTC().UnixNano(),
	}
	sys := reflect.ValueOf(info.Sys())
	if sys.IsValid() && sys.Kind() == reflect.Pointer {
		sys = sys.Elem()
	}
	if sys.IsValid() && sys.Kind() == reflect.Struct {
		if f := sys.FieldByName("Dev"); f.IsValid() && f.CanUint() {
			stamp.hasSys = true
			stamp.dev = f.Uint()
		} else if f.IsValid() && f.CanInt() {
			stamp.hasSys = true
			stamp.dev = uint64(f.Int())
		}
		if f := sys.FieldByName("Ino"); f.IsValid() && f.CanUint() {
			stamp.hasSys = true
			stamp.ino = f.Uint()
		}
		for _, name := range []string{"Ctim", "Ctimespec"} {
			if ts := sys.FieldByName(name); ts.IsValid() && ts.Kind() == reflect.Struct {
				if sec := ts.FieldByName("Sec"); sec.IsValid() && sec.CanInt() {
					stamp.ctimeSec = sec.Int()
				}
				if nsec := ts.FieldByName("Nsec"); nsec.IsValid() && nsec.CanInt() {
					stamp.ctimeNsec = nsec.Int()
				}
				break
			}
		}
	}
	return stamp
}

func currentFdStatStamp(_ *os.File) (localStatStamp, error) {
	return localStatStamp{}, os.ErrInvalid
}
