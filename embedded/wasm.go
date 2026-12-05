//go:build js && wasm

package embedded

// wasm32 导出面（GOOS=js / GOARCH=wasm）：把导出函数挂到 globalThis，
// 供浏览器内 JS 宿主调用。参数/返回都是 UTF-8 JSON 字符串（内存约定见
// workspace-spec/docs/embedded-abi.md）；驱动 IO 面不进 wasm。
//
// 注意：本文件只在 js/wasm 构建时参与；内核能力代码零改动。
import "syscall/js"

// WasmExports 返回注册的导出名清单（供测试/文档核对 ABI 一致性）。
func WasmExports() []string {
	return []string{"dbcore_abi_handshake", "dbcore_dispatch"}
}

func init() {
	global := js.Global()
	global.Set("dbcore_abi_handshake", js.FuncOf(func(this js.Value, args []js.Value) any {
		return string(Handshake())
	}))
	global.Set("dbcore_dispatch", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 {
			return `{"error":"EMBEDDED_ERR_INVALID_ARGUMENT: missing request"}`
		}
		return string(Dispatch([]byte(args[0].String())))
	}))
}
