#!/bin/sh
# PK95 PlanBoard auf einem Linux-Server mit systemd installieren (als root):
#
#   curl -fsSL https://github.com/PhilippKuhlmann/pk95planboard/releases/latest/download/install.sh | sh
#   … | sh -s -- --listen :8095 --url https://planboard.example.com
#
# Lädt nur das Programm; "pk95planboard install" holt und prüft dann alles Weitere (signiert).
set -eu

main() {
	base="${PK95PLANBOARD_RELEASES:-https://github.com/PhilippKuhlmann/pk95planboard/releases}"
	[ "$(id -u)" = 0 ] || { echo "Bitte als root ausführen." >&2; exit 1; }
	[ "$(uname -s)" = Linux ] && command -v systemctl >/dev/null 2>&1 || { echo "Nötig ist ein Linux mit systemd." >&2; exit 1; }
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) echo "Nicht unterstützt: $(uname -m)" >&2; exit 1 ;;
	esac
	dir="$(mktemp -d)"
	trap 'rm -rf "$dir"' EXIT
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL -o "$dir/pk95planboard" "$base/latest/download/pk95planboard-linux-$arch"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$dir/pk95planboard" "$base/latest/download/pk95planboard-linux-$arch"
	else
		echo "curl oder wget fehlt." >&2
		exit 1
	fi
	chmod 755 "$dir/pk95planboard"
	"$dir/pk95planboard" install "$@" </dev/null
}

main "$@"
