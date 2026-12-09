#!/bin/sh
set -eu

architecture=${1:-}
case "$architecture" in
    arm64|amd64|multi) ;;
    *)
        echo "Set FUNCTION_ARCH to arm64, amd64, or multi to match your OCI Functions application." >&2
        exit 2
        ;;
esac

mkdir -p bin
staging=$(mktemp -d bin/.function-build.XXXXXX)
trap 'rm -rf "$staging"' EXIT
trap 'exit 1' HUP INT TERM

build_function() {
    GOOS=linux GOARCH="$1" CGO_ENABLED=0 GOGC=50 go build -mod=readonly -p 1 \
        -tags oci_function,timetzdata -trimpath -ldflags="-s -w" -o "$2" ./src
    chmod 755 "$2"
}

if [ "$architecture" = multi ]; then
    mkdir "$staging/fn-arch-x86" "$staging/fn-arch-arm"
    build_function amd64 "$staging/fn-arch-x86/func"
    build_function arm64 "$staging/fn-arch-arm/func"
    set -- fn-arch-x86/func fn-arch-arm/func
else
    build_function "$architecture" "$staging/func"
    set -- func
fi

(cd "$staging" && zip -q function.zip "$@")
archive="bin/oci-frugal-function-$architecture.zip"
mv "$staging/function.zip" "$archive"
printf 'Created %s\n' "$archive"
