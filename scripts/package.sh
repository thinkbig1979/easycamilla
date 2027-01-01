#!/bin/sh
# Builds all packages in dist/. Usage: scripts/package.sh [version]
set -eu
cd "$(dirname "$0")/.."
export VERSION="${1:-$(cat VERSION)}"
export MAINTAINER="${MAINTAINER:-EasyCamilla}"
rm -rf dist
mkdir -p dist/build

# The licences of everything that is compiled in ask for their text to be included.
{
	echo "EasyCamilla contains the following software."
	go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/easycamilla | sort -u | while read -r path version dir; do
		found=no
		for f in "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/NOTICE* "$dir"/THIRD_PARTY*; do
			[ -f "$f" ] || continue
			found=yes
			printf '\n\n======== %s %s: %s\n\n' "$path" "$version" "$(basename "$f")"
			cat "$f"
		done
		[ $found = yes ] || { echo "no licence found for $path" >&2; exit 1; }
	done
	printf '\n\n======== The Go standard library\n\n'
	cat "$(go env GOROOT)/LICENSE"
} > dist/build/THIRD_PARTY_LICENSES.txt

GOBIN="$PWD/dist/build" go install github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2

build() {
	export ARCH="$1"
	CGO_ENABLED=0 GOARCH=$ARCH go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "dist/build/$ARCH/easycamilla" ./cmd/easycamilla
	for kind in deb rpm archlinux; do
		dist/build/nfpm package --config packaging/nfpm.yaml --packager $kind --target dist/
	done
	name="easycamilla-$VERSION-linux-$ARCH"
	mkdir "dist/build/$name"
	cp -r "dist/build/$ARCH/easycamilla" packaging/install.sh packaging/easycamilla.desktop packaging/easycamilla.svg packaging/icons LICENSE dist/build/THIRD_PARTY_LICENSES.txt "dist/build/$name/"
	tar -C dist/build --owner=0 --group=0 -czf "dist/$name.tar.gz" "$name"
}
build amd64 & one=$!
build arm64 & two=$!
wait $one
wait $two
rm -rf dist/build
(cd dist && sha256sum -- * > SHA256SUMS)
ls -l dist
