#!/usr/bin/env bash
# v5 #4 嵌入式构建面：主三平台 c-shared + c-archive + js/wasm。
# 能力面代码零改动——只加构建目标；交叉编译矩阵按 v5 §残留风险先窄后宽。
set -euo pipefail
cd "$(dirname "$0")/.."

OUT="build/embedded"
mkdir -p "$OUT"

echo "[embedded] c-shared (host)"
CGO_ENABLED=1 go build -buildmode=c-shared -o "$OUT/libdbcore.so" ./cmd/dbcore-cgo

echo "[embedded] c-archive (host)"
CGO_ENABLED=1 go build -buildmode=c-archive -o "$OUT/libdbcore.a" ./cmd/dbcore-cgo

echo "[embedded] wasm32 (GOOS=js/GOARCH=wasm, node-executable main)"
CGO_ENABLED=0 GOOS=js GOARCH=wasm go build -o "$OUT/dbcore.wasm" ./cmd/dbcore-wasm

echo "[embedded] main three-platform cross c-shared (when cross C toolchain present):"
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  GOOS=${target%/*} GOARCH=${target#*/}
  # 交叉 cgo 需要对应平台的 C 交叉编译器；缺失时如实跳过，不冒充绿。
  if CGO_ENABLED=1 GOOS="$GOOS" GOARCH="$GOARCH" go build -buildmode=c-shared \
       -o "$OUT/libdbcore-${GOOS}-${GOARCH}.so" ./cmd/dbcore-cgo 2>/dev/null; then
    echo "  OK $target"
  else
    echo "  SKIP $target (no cross C toolchain on this host)"
  fi
done

echo "[embedded] artifacts:"
ls -la "$OUT"
