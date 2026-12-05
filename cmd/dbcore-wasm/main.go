//go:build js && wasm

// Command dbcore-wasm 是 v5 #4 的 wasm32 交付物：把 embedded 包的导出函数
// （经 init 挂到 globalThis）打成一个 node 可执行的 wasm 模块。
// 能力语义全部来自 embedded.Dispatch，本文件只提供运行时入口，零业务逻辑。
package main

import (
	_ "github.com/Ben-guanzhi/dbcore/embedded"
	"syscall/js"
)

func main() {
	// 保持事件循环存活，让宿主能持续调用 globalThis.dbcore_dispatch。
	done := make(chan struct{})
	js.Global().Set("dbcore_ready", true)
	<-done
}
