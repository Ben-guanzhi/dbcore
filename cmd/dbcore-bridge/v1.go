package main

// v1 协议常量：值来自 workspace-spec/plugin-protocol/PROTOCOL-v1.md（L0 契约）。
//
// 为什么本地声明而不 import plugin-runtime/protocol：
//   dbcore-bridge 是 L1 内核的 cmd，plugin-runtime 是 L2 平台服务。
//   让 L1 import L2 会违反「只允许上层依赖下层」的架构宪法，并且
//   plugin-runtime/protocol 反向 import dbcore，会形成跨模块回环。
//   两个包都镜像同一份 L0 规范，值一致；这里只复述常量，不复制协议实现。
//
// 新增方法/错误码是 v1「只加不改」的加法式演进（PROTOCOL-v1.md §4），不 bump 版本。

const (
	// 错误码（PROTOCOL-v1.md §2）。这些值写入 plugindriver.Response.Code 字段，
	// 该字段在 L1 的 proto.go:64 已存在，无需改协议结构。
	v1ErrNotSupported    = "ERR_NOT_SUPPORTED"
	v1ErrInvalidArgument = "ERR_INVALID_ARGUMENT"
	v1ErrConnection      = "ERR_CONNECTION"
	v1ErrInternal        = "ERR_INTERNAL"

	// v1 永久方法（PROTOCOL-v1.md §6）。
	v1MethodPing    = "ping"
	v1MethodClose   = "close"
	v1MethodExecute = "execute"

	// sidecar 特有的声明式动作方法（v1 加法式扩展）。
	v1MethodConnListActions = "connListActions"
	v1MethodConnRunAction   = "connRunAction"
)

// pongPayload 是 v1 ping 的响应（Pong{Methods}），宿主据此裁剪能力面。
// 用本地 struct 而非 L2 的 protocol.Pong，保持 L1 零新增依赖。
type pongPayload struct {
	Methods []string `json:"methods,omitempty"`
}

// supportedMethods 是 sidecar 在 ping 时声明的方法清单。
// execute 是 v1 二进制门禁要求的能力；connListActions/connRunAction 是 sidecar 的核心能力。
func supportedMethods() []string {
	return []string{
		v1MethodPing,
		v1MethodClose,
		v1MethodExecute,
		v1MethodConnListActions,
		v1MethodConnRunAction,
		// v4 #5 additive capability-sidecar methods.
		methodCapList,
		methodCapSQLFormat,
		methodCapSQLRisk,
		methodCapMasking,
		methodCapSchemaDiff,
	}
}
