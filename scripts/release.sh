#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-or-later
fail() { printf '%s\n' "$*" >&2; exit 1; }

app=overlook
version=$(cat VERSION) || exit 1
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'Invalid VERSION'
[[ $# == 1 ]] || fail 'Usage: scripts/release.sh OUTPUT_DIRECTORY'
mkdir -p "$1" || exit 1
output=$(realpath "$1") || exit 1
work=$(mktemp -d) || exit 1
trap 'rm -rf "$work"' EXIT

export GOWORK=off GOTOOLCHAIN=local
arch=$(go env GOARCH) || exit 1
[[ $(go env GOOS) == linux && ( $arch == amd64 || $arch == arm64 ) ]] || fail 'Build on Linux amd64 or arm64'
name="${app}_${version}_linux_${arch}"
stage="$work/$name"
mkdir "$stage" || exit 1
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$version" -o "$stage/$app" ./cmd/overlook || exit 1
test "$("$stage/$app" --version)" = "$version" || fail 'Unexpected binary version'
cp -R LICENSE README.md deploy docs "$stage/" || exit 1
makeinfo --no-split -o "$stage/docs/overlook.info" docs/overlook.texi || exit 1
tar -czf "$output/$name.tar.gz" -C "$work" "$name" || exit 1
