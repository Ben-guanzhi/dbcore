//go:build cgo

// Command dbcore-cgo 是 v5 #4 的 cgo 库入口（c-shared / c-archive 目标）。
// 它只导入 embedded 包以触发 //export 符号，本身无 main 逻辑、零业务代码。
package main

import (
	_ "github.com/Ben-guanzhi/dbcore/embedded"
)

// c-shared/c-archive 不运行 main；提供一个空实现以满足 Go 编译器。
func main() {}
