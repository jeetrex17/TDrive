#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d /tmp/tdrive-appimage-launcher.XXXXXX)"
trap 'rm -rf "$work"' EXIT
appdir="$work/App With Spaces.AppDir"
mkdir -p "$appdir/usr/bin" "$appdir/apprun-hooks" "$work/bin"
cp "$SCRIPT_DIR/../build/linux/AppRun" "$appdir/AppRun"
cat > "$work/bin/env" <<'SH'
#!/usr/bin/env bash
set -eu
if [ "$*" = '-u LD_LIBRARY_PATH /lib64/ld-linux-x86-64.so.2 --list libGLESv2.so.2' ]; then
  [ "$TDRIVE_FIXTURE_HOST_GLES" = yes ]
  exit
fi
exec /usr/bin/env "$@"
SH
cat > "$work/bin/ldd" <<'SH'
#!/usr/bin/env bash
set -eu
[ "${LD_LIBRARY_PATH+x}" = '' ]
[ "$1" = '-r' ]
[ "$2" = "$APPDIR/usr/bin/TDrive" ]
printf '\tlibwebkit2gtk-4.1.so.0 => /usr/lib64/libwebkit2gtk-4.1.so.0 (0x1)\n'
case "$TDRIVE_FIXTURE_HOST_ABI" in
  ready|legacy) ;;
  missing) printf '\tlibgtk-3.so.0 => not found\n' ;;
  unresolved) printf 'undefined symbol: webkit_fixture_symbol (%s)\n' "$2" ;;
esac
SH
cat > "$appdir/apprun-hooks/fixture.sh" <<'SH'
export TDRIVE_HOOK_LOADED=yes
SH
cat > "$appdir/usr/bin/TDrive" <<'SH'
#!/usr/bin/env bash
set -eu
if [[ "$TDRIVE_FIXTURE_HOST_ABI" = ready || "$TDRIVE_FIXTURE_HOST_ABI" = legacy ]]; then
  [ "$PWD" = "$TDRIVE_FIXTURE_CWD" ]
  [ "${TDRIVE_HOOK_LOADED+x}" = '' ]
  [ "${LD_LIBRARY_PATH+x}" = '' ]
else
  [ "$PWD" = "$APPDIR/usr" ]
  [ "$TDRIVE_HOOK_LOADED" = yes ]
  library_path="$APPDIR/usr/lib:$APPDIR/usr/lib/x86_64-linux-gnu"
  if [ "$TDRIVE_FIXTURE_HOST_GLES" = no ]; then
    library_path="$library_path:$APPDIR/usr/lib/tdrive-gles"
  fi
  [ "$LD_LIBRARY_PATH" = "$library_path" ]
fi
if [ "$TDRIVE_FIXTURE_HOST_ABI" = legacy ]; then
  [ "${GTK_DATA_PREFIX+x}${GTK_EXE_PREFIX+x}${GTK_THEME+x}${GIO_MODULE_DIR+x}" = '' ]
  [ "$GTK_PATH" = '/custom/gtk' ]
  [ "$XDG_DATA_DIRS" = '/custom/share:/usr/share' ]
fi
[ "$APPIMAGE" = '/fixture/TDrive.AppImage' ]
[ "$1" = 'argument with spaces' ]
[ "$2" = '--fixture' ]
[ "${WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS:-}" = '' ]
SH
chmod +x "$appdir/usr/bin/TDrive" "$work/bin/ldd" "$work/bin/env"
run_launcher() {
  local host_abi="$1" host_gles="$2"
  shift 2
  if ! env APPIMAGE=/fixture/TDrive.AppImage LD_LIBRARY_PATH=/bad/host/path PATH="$work/bin:$PATH" \
    TDRIVE_FIXTURE_HOST_ABI="$host_abi" TDRIVE_FIXTURE_HOST_GLES="$host_gles" TDRIVE_FIXTURE_CWD="$PWD" \
    "$@" bash "$appdir/AppRun" 'argument with spaces' --fixture; then
    echo "AppImage launcher failed with host dependencies: $host_abi (host GLES: $host_gles)" >&2
    exit 1
  fi
}
run_launcher ready yes
run_launcher missing yes
run_launcher missing no
run_launcher unresolved yes
legacy_appdir="$work/Previous AppDir"
legacy_data_dirs="$legacy_appdir/usr/share:/usr/share:"
run_launcher legacy yes "GTK_DATA_PREFIX=$legacy_appdir" "GTK_EXE_PREFIX=$legacy_appdir//usr" \
  'GTK_THEME=Adwaita:dark' "GIO_MODULE_DIR=$legacy_appdir//usr/lib/gio/modules" \
  'GTK_PATH=/custom/gtk' "XDG_DATA_DIRS=${legacy_data_dirs}${legacy_data_dirs}/custom/share:/usr/share"
echo 'AppImage launcher host and bundled runtime tests passed'
