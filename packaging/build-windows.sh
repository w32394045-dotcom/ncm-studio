#!/usr/bin/env bash
# Packages the Windows builds, in the two shapes a Windows user expects.
#
# Every .zip holds the .exe, the launcher that opens the browser and starts the
# server, and a short readme in the language the launcher's user most likely
# reads. Nothing is installed by it: extracting and double-clicking is the whole
# procedure, which is the point of shipping a single static binary.
#
# The .exe setup file next to each zip is the other shape: the same program
# installed for the current user, with a start menu entry, a desktop shortcut
# and an uninstaller that "Apps & features" knows about. It is built by
# packaging/windows/make-setup.sh, which needs makensis; see the comment at the
# call below for why that only ever runs in CI.
set -Eeuo pipefail

VERSION="${VERSION:?set VERSION}"
VERSION="${VERSION#v}"
DIST="${DIST:-dist}"
WORK="${WORK:-build-windows}"

rm -rf "$WORK"
mkdir -p "$WORK"

for arch in amd64 arm64; do
  exe="$DIST/ncm-studio-windows-${arch}.exe"
  [ -f "$exe" ] || { echo "missing $exe" >&2; exit 1; }

  stage="$WORK/ncm-studio-${VERSION}-windows-${arch}"
  mkdir -p "$stage"
  install -m 0755 "$exe" "$stage/ncm-studio.exe"
  install -m 0644 packaging/windows/start-ncm-studio.bat "$stage/start-ncm-studio.bat"
  install -m 0644 packaging/windows/README-zh.txt "$stage/说明.txt"
  install -m 0644 README.md "$stage/README.md"
  install -m 0644 README.zh.md "$stage/README.zh.md"

  # Zip from inside the directory so the archive has no leading path component:
  # extracting it gives a folder of files rather than a folder in a folder.
  ( cd "$WORK" && zip -q -r -9 "../$DIST/ncm-studio-${VERSION}-windows-${arch}.zip" \
      "ncm-studio-${VERSION}-windows-${arch}" )
  echo "built $DIST/ncm-studio-${VERSION}-windows-${arch}.zip"
done

# Same files, installed this time: makensis compiles a setup .exe per
# architecture from the exe that was just zipped, so a failure here fails the
# job rather than shipping half a release. It stays out of a developer's way —
# NSIS is not installed on the Windows box this repository is developed on, and
# the user asked for every artifact to be built in CI — so the whole step is
# only ever exercised by the workflow.
VERSION="$VERSION" DIST="$DIST" bash packaging/windows/make-setup.sh amd64 arm64

ls -lh "$DIST"/*.zip "$DIST"/*-setup.exe
