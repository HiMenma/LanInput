#!/bin/sh
# Build the Windows receiver binaries (service + tray) with the correct PE
# subsystem: lan-input-service.exe is a console app (subsystem 3) and
# lan-input-tray.exe is a GUI app (subsystem 2) so double-clicking the tray
# never opens a black console window. The tray build always passes
# -H=windowsgui; the script reads the PE OptionalHeader.Subsystem field of
# every output and fails if a binary has the wrong subsystem.
#
# Usage: scripts/build-windows.sh [amd64|arm64|all] [output-dir]
#   arch defaults to "all"; output-dir defaults to build/windows (relative
#   paths are resolved from the repository root).
# Requires Go 1.27+ (no cgo).
set -eu

usage() {
	cat <<'EOF'
Usage: scripts/build-windows.sh [amd64|arm64|all] [output-dir]

Builds lan-input-service (console subsystem 3) and lan-input-tray (GUI
subsystem 2, -H=windowsgui) for Windows and verifies the PE subsystem of
each binary. arch defaults to "all"; output-dir defaults to build/windows.
EOF
}

arch="${1:-all}"
case "$arch" in
	amd64 | arm64 | all) ;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "build-windows.sh: unknown architecture '$arch' (want amd64, arm64 or all)" >&2
		exit 2
		;;
esac

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
out_dir="${2:-$root/build/windows}"
case "$out_dir" in
	/*) ;;
	*) out_dir="$root/$out_dir" ;;
esac
mkdir -p "$out_dir"
cd "$root"

if [ "$arch" = "all" ]; then
	arches="amd64 arm64"
else
	arches="$arch"
fi

# pe_subsystem prints the PE OptionalHeader.Subsystem value (uint16 at
# e_lfanew + 92) of a Windows PE file.
pe_subsystem() {
	e_lfanew=$(od -A n -t u4 -j 60 -N 4 "$1" | tr -d ' \n')
	od -A n -t u2 -j $((e_lfanew + 92)) -N 2 "$1" | tr -d ' \n'
}

verify_subsystem() {
	file=$1
	want=$2
	name=$3
	got=$(pe_subsystem "$file")
	if [ "$got" != "$want" ]; then
		echo "build-windows.sh: $file has PE subsystem $got, want $want ($name)" >&2
		echo "  tray must be built with -ldflags \"-s -w -H=windowsgui\" (GUI subsystem 2)" >&2
		exit 1
	fi
	echo "built $file (PE subsystem $got: $name)"
}

for a in $arches; do
	service="$out_dir/lan-input-service-$a.exe"
	tray="$out_dir/lan-input-tray-$a.exe"
	echo "building Windows/$a service..."
	GOOS=windows GOARCH="$a" CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" \
		-o "$service" ./cmd/lan-input-service
	echo "building Windows/$a tray..."
	GOOS=windows GOARCH="$a" CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H=windowsgui" \
		-o "$tray" ./cmd/lan-input-tray
	verify_subsystem "$service" 3 "console"
	verify_subsystem "$tray" 2 "GUI"
done
