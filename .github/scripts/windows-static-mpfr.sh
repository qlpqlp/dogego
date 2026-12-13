#!/usr/bin/env bash
# Copyright (c) 2026 Paulo Vidal (https://x.com/inevitable360, https://github.com/qlpqlp)
# SPDX-License-Identifier: MIT
#
# MSYS2's libmpfr.a is built against the GMP DLL. Its objects reference
# __imp___gmp* even when you pass -Bstatic, so the packaged .a cannot be
# static-linked. Rebuild MPFR against the static libgmp.a.
#
# Go's link.exe starts gcc as a Windows process, so -L must be a Windows
# path (cygpath -m). An MSYS /d/a/... path is ignored and gcc falls back to
# /mingw64/lib/libmpfr.a.
#
# Usage (cwd: core/): windows-static-mpfr.sh MINGW_PREFIX
# Writes .ci-static/cgo-env.sh
set -euo pipefail

MINGW_PREFIX="${1:?mingw prefix required (for example /mingw64)}"
MPFR_VERSION=4.2.2
ROOT="$(pwd)/.ci-static"

case "$(basename "$MINGW_PREFIX")" in
  clangarm64) HOST_TRIPLE=aarch64-w64-mingw32 ;;
  mingw32) HOST_TRIPLE=i686-w64-mingw32 ;;
  *) HOST_TRIPLE=x86_64-w64-mingw32 ;;
esac

if [[ -x "$MINGW_PREFIX/bin/gcc" ]]; then
  CC_BIN="$MINGW_PREFIX/bin/gcc"
elif [[ -x "$MINGW_PREFIX/bin/clang" ]]; then
  CC_BIN="$MINGW_PREFIX/bin/clang"
else
  echo "no gcc or clang under $MINGW_PREFIX/bin" >&2
  exit 1
fi

for f in "$MINGW_PREFIX/lib/libgmp.a" "$MINGW_PREFIX/lib/libzstd.a" "$MINGW_PREFIX/include/gmp.h"; do
  test -f "$f" || { echo "missing $f" >&2; exit 1; }
done

rm -rf "$ROOT"
mkdir -p "$ROOT/src" "$ROOT/gmp-only/lib" "$ROOT/gmp-only/include"
cp "$MINGW_PREFIX/lib/libgmp.a" "$ROOT/gmp-only/lib/"
cp "$MINGW_PREFIX/include/gmp.h" "$ROOT/gmp-only/include/"

export PATH="$MINGW_PREFIX/bin:/usr/bin:$PATH"
export CC="$CC_BIN"
export CFLAGS="-O2 -DGMP_STATICLIB"
export CPPFLAGS="-DGMP_STATICLIB"
export LDFLAGS="-L$ROOT/gmp-only/lib"
unset LIBRARY_PATH PKG_CONFIG_PATH || true

echo "building static mpfr ${MPFR_VERSION} (${HOST_TRIPLE}) with ${CC_BIN}"
cd "$ROOT/src"
curl -fsSL --retry 5 --retry-delay 2 \
  "https://ftpmirror.gnu.org/mpfr/mpfr-${MPFR_VERSION}.tar.xz" \
  -o "mpfr-${MPFR_VERSION}.tar.xz"
tar -xf "mpfr-${MPFR_VERSION}.tar.xz"
cd "mpfr-${MPFR_VERSION}"

if ! ./configure \
  --prefix="$ROOT/prefix" \
  --host="$HOST_TRIPLE" \
  --build="$HOST_TRIPLE" \
  --enable-static \
  --disable-shared \
  --with-gmp="$ROOT/gmp-only"; then
  echo "==== mpfr config.log (tail) ===="
  tail -n 80 config.log || true
  exit 1
fi

make -j"$(nproc 2>/dev/null || echo 2)"
make install

mkdir -p "$ROOT/prefix/lib" "$ROOT/prefix/include"
cp "$MINGW_PREFIX/lib/libgmp.a" "$ROOT/prefix/lib/"
cp "$MINGW_PREFIX/lib/libzstd.a" "$ROOT/prefix/lib/"
cp "$MINGW_PREFIX/include/gmp.h" "$ROOT/prefix/include/"

test -f "$ROOT/prefix/lib/libmpfr.a"
if nm "$ROOT/prefix/lib/libmpfr.a" | grep -q '__imp___gmp'; then
  echo "::error::rebuilt libmpfr.a still references GMP DLL imports"
  nm "$ROOT/prefix/lib/libmpfr.a" | grep '__imp___gmp' | head || true
  exit 1
fi

LIB_WIN="$(cygpath -m "$ROOT/prefix/lib")"
INC_WIN="$(cygpath -m "$ROOT/prefix/include")"
cat > "$ROOT/cgo-env.sh" <<EOF
export CGO_CPPFLAGS="-DGMP_STATICLIB -I${INC_WIN}"
export CGO_CFLAGS="-DGMP_STATICLIB -I${INC_WIN}"
export CGO_LDFLAGS="-L${LIB_WIN} -Wl,-Bstatic -lmpfr -lgmp -lzstd -Wl,-Bdynamic -lbcrypt -static-libgcc"
unset LIBRARY_PATH || true
unset PKG_CONFIG_PATH || true
EOF

echo "static mpfr ready"
echo "CGO_CPPFLAGS=-DGMP_STATICLIB -I${INC_WIN}"
echo "CGO_LDFLAGS=-L${LIB_WIN} -Wl,-Bstatic -lmpfr -lgmp -lzstd -Wl,-Bdynamic -lbcrypt -static-libgcc"
