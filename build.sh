#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT_DIR"

echo "[1/2] 构建前端资源到 internal/webui/dist..."
if [ ! -d frontend/node_modules ]; then
  npm --prefix frontend ci
fi
npm --prefix frontend run build

echo "[2/2] 编译包含内嵌前端的 Go 单二进制..."
mkdir -p dist
CGO_ENABLED=0 go build -tags embed_webui -trimpath -ldflags="-s -w" -o dist/xph ./cmd/xph
echo "构建完成: dist/xph"
