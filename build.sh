#!/usr/bin/env sh
set -eu

mkdir -p ./bin
export CGO_ENABLED=0

echo "Building ./bin/rssh-linux-amd64..."
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o ./bin/rssh-linux-amd64 ./cmd/rssh

echo "Building ./bin/rssh-linux-arm64..."
GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o ./bin/rssh-linux-arm64 ./cmd/rssh

echo "Building ./bin/rssh-linux-armv7..."
GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o ./bin/rssh-linux-armv7 ./cmd/rssh

echo "Building ./bin/rssh-windows-amd64.exe..."
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o ./bin/rssh-windows-amd64.exe ./cmd/rssh

ls -lh ./bin
