#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p build
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o build/canvas-demo.exe ./cmd/canvas-demo
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -o build/canvas-demo-amd64 ./cmd/canvas-demo
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o build/canvas-demo-arm64 ./cmd/canvas-demo
ls -lh build
