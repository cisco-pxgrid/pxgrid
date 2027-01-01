#!/bin/sh
# Copies the license files of Go and of every module linked into pxgridctl,
# for any release GOOS, into DIR. Release archives ship DIR so binary copies
# carry the notices their dependencies' licenses require.
set -eu
out=${1:?usage: $0 DIR}
rm -rf "$out"
mkdir -p "$out/go"
goroot=$(go env GOROOT)
for f in "$goroot/LICENSE" "$goroot/../LICENSE"; do # the latter for Homebrew's layout
	if [ -f "$f" ]; then
		cp "$f" "$out/go/"
		break
	fi
done
if [ ! -f "$out/go/LICENSE" ]; then
	echo "$0: Go's LICENSE not found near $goroot" >&2
	exit 1
fi

for goos in linux darwin windows; do
	GOOS=$goos go list -deps -f '{{with .Module}}{{.Path}} {{.Dir}}{{end}}' ./cmd/pxgridctl
done | sort -u | while read -r mod dir; do
	[ -n "$mod" ] || continue # standard library packages
	mkdir -p "$out/$mod"
	found=
	for f in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE*; do
		if [ -f "$f" ]; then
			cp "$f" "$out/$mod/"
			found=1
		fi
	done
	if [ -z "$found" ]; then
		echo "$0: no license file in $mod ($dir)" >&2
		exit 1
	fi
done
