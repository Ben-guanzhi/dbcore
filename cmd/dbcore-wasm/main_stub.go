//go:build !js || !wasm

// 非 js/wasm 目标下本命令无意义：提供空入口以保持 `go build ./...` 全绿。
package main

func main() {}
