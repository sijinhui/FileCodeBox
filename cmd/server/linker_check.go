//go:build sizecheck

package main

import "reflect"

type linkerProbe byte

// Never called by the application. A variable MethodByName in any reachable
// dependency makes the linker keep this method and its unique error string.
func (linkerProbe) UnreachableMethodForSizeCheck() {
	panic("filecodebox: unreachable dynamic-method retention sentinel")
}

func init() {
	// Make the type reachable without making any of its methods reachable.
	if reflect.TypeOf(linkerProbe(0)).Size() != 1 {
		panic("unexpected linker probe type")
	}
}
