#!/usr/bin/env bash
# Builds the Windows setup .exe with makensis, which cross-compiles the
# installer on Linux: no wine, no Windows machine, no container needed.
#
# Called by build-windows.sh once the single-file .exe for each architecture
# exists. Running it by hand is fine too, as long as those files are there:
#
#   VERSION=1.2.3 bash packaging/windows/make-setup.sh amd64 arm64
#
# Environment: VERSION (required, a leading "v" is stripped), DIST (default:
# dist), WORK (default: build-windows). Arguments: the architectures to build,
# defaulting to amd64 and arm64.
set -Eeuo pipefail

VERSION="${VERSION:?set VERSION}"
VERSION="${VERSION#v}"
DIST="${DIST:-dist}"
WORK="${WORK:-build-windows}"

# makensis changes its working directory to the directory of the .nsi before it
# resolves any file, so build from a known root and hand it absolute paths
# rather than hoping the caller stood in the right place.
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"

if ! command -v makensis >/dev/null 2>&1; then
  echo "makensis not found: the setup .exe needs NSIS 3" >&2
  echo "  Debian/Ubuntu: sudo apt-get install -y nsis" >&2
  exit 1
fi

# VIProductVersion is X.X.X.X with each part 0..65535 and nothing else. A tag
# version (1.2.3) maps straight on; a dated manual build (20261127-abc1234) has
# no numeric form at all, so fall back to 0.0.0.0 instead of failing the
# compile — the real version still reaches DisplayVersion and the version
# resource strings, where any text is allowed.
version_num="0.0.0.0"
if [[ "$VERSION" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
  major="${BASH_REMATCH[1]}"
  minor="${BASH_REMATCH[2]}"
  patch="${BASH_REMATCH[3]}"
  if ((10#$major <= 65535 && 10#$minor <= 65535 && 10#$patch <= 65535)); then
    version_num="${major}.${minor}.${patch}.0"
  fi
fi

# DIST and WORK are documented as overridable and are relative to the
# repository root, which is where the packaging scripts stand. makensis is the
# exception: it changes its working directory to the .nsi's directory before it
# resolves a path, so every path it is handed is made absolute first.
case "$DIST" in
  /*) dist="$DIST" ;;
  *) dist="$root/$DIST" ;;
esac
case "$WORK" in
  /*) work="$WORK" ;;
  *) work="$root/$WORK" ;;
esac

mkdir -p "$work"
ico="$work/ncm-studio.ico"
# The icon comes from source like every other asset in this repository:
# packaging/icon draws the mark and writes the bitmap-flavoured .ico that NSIS
# and the Windows shell both read.
go run ./packaging/icon "$ico"

archs=("$@")
if [ "${#archs[@]}" -eq 0 ]; then
  archs=(amd64 arm64)
fi

for arch in "${archs[@]}"; do
  src="$dist/ncm-studio-windows-${arch}.exe"
  [ -f "$src" ] || {
    echo "missing $src: build the Windows binaries before the installer" >&2
    exit 1
  }
  out="$dist/ncm-studio-${VERSION}-windows-${arch}-setup.exe"

  echo "── makensis: ncm-studio-${VERSION}-windows-${arch}-setup.exe"
  makensis \
    -DAPPVERSION="$VERSION" \
    -DVERSIONNUM="$version_num" \
    -DARCH="$arch" \
    -DSRCEXE="$src" \
    -DOUTFILE="$out" \
    -DICON="$ico" \
    packaging/windows/ncm-studio.nsi

  # makensis exiting 0 is not proof the artifact is a Windows executable, and a
  # stub of a file would still be uploaded and checksummed. Check what was
  # written, the same way the workflow checks the binaries.
  [ -f "$out" ] || {
    echo "makensis produced no $out" >&2
    exit 1
  }
  kind="$(file -b "$out" 2>/dev/null || true)"
  case "$kind" in
    *PE32*) ;;
    *)
      echo "not a Windows executable: $out ($kind)" >&2
      exit 1
      ;;
  esac
  size="$(wc -c <"$out" | tr -d '[:space:]')"
  if [ "$size" -lt 1048576 ]; then
    echo "$out is only $size bytes: too small to be the installer" >&2
    exit 1
  fi
  echo "built $DIST/ncm-studio-${VERSION}-windows-${arch}-setup.exe ($size bytes)"
done
