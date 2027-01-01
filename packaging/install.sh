#!/bin/sh
# Installs EasyCamilla for this user, without a password.
# Uninstall: ./install.sh --remove   (your profiles stay)
set -eu
cd "$(dirname "$0")"
bin="$HOME/.local/bin"
share="${XDG_DATA_HOME:-$HOME/.local/share}"
sizes="16 24 32 48 64 128 256"
if [ "${1:-}" = "--remove" ]; then
	if [ -x "$bin/easycamilla" ]; then
		# Off, muted if that is louder, and no start at login.
		"$bin/easycamilla" leave || {
			echo "EasyCamilla is NOT removed, because the filters could not be turned off. Solve the problem above, then try again." >&2
			exit 1
		}
	fi
	rm -f "$bin/easycamilla" "$share/applications/easycamilla.desktop" "$share/icons/hicolor/scalable/apps/easycamilla.svg"
	for s in $sizes; do rm -f "$share/icons/hicolor/${s}x$s/apps/easycamilla.png"; done
	echo "EasyCamilla is removed. Your profiles are still in $share/easycamilla"
	exit 0
fi
install -Dm755 easycamilla "$bin/easycamilla"
# The menu of the desktop may not have ~/.local/bin in its PATH.
mkdir -p "$share/applications"
sed "s|^Exec=easycamilla|Exec=\"$bin/easycamilla\"|" easycamilla.desktop > "$share/applications/easycamilla.desktop"
install -Dm644 easycamilla.svg "$share/icons/hicolor/scalable/apps/easycamilla.svg"
for s in $sizes; do install -Dm644 "icons/$s.png" "$share/icons/hicolor/${s}x$s/apps/easycamilla.png"; done
echo "EasyCamilla is installed. Open it from the menu, or run: $bin/easycamilla"
