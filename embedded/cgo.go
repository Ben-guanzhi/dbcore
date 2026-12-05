//go:build cgo

// cgo 导出面（c-shared / c-archive 目标）：把 UTF-8 JSON 字节缓冲交给
// 平台无关 Dispatch。内存约定（调用方分配/释放，不跨调用持有指针）见
// workspace-spec/docs/embedded-abi.md。本文件只在 cgo 构建时参与；
// 内核能力代码零改动。

package embedded

/*
#include <stdlib.h>
*/
import "C"

import "unsafe"

//export dbcore_abi_handshake
func dbcore_abi_handshake() *C.char {
	return (*C.char)(C.CBytes(Handshake()))
}

//export dbcore_dispatch
func dbcore_dispatch(ptr *C.char, length C.int) *C.char {
	// C.GoBytes 复制一份，避免持有跨调用指针（内存约定红线）。
	raw := C.GoBytes(unsafe.Pointer(ptr), length)
	return (*C.char)(C.CBytes(Dispatch(raw)))
}

//export dbcore_free
func dbcore_free(ptr *C.char) {
	C.free(unsafe.Pointer(ptr))
}
