#!/bin/sh
# Runs before the package is removed: deb, rpm and Arch. For each logged-in
# user, the filters go off and nothing of us stays behind. The normal output
# comes back muted if it would be louder. This never stops the removal.
leave() {
	cd /
	for dir in /run/user/*; do
		uid=$(stat -c %u "$dir" 2>/dev/null) || continue
		[ "$uid" != 0 ] || continue
		entry=$(getent passwd "$uid") || continue
		home=$(echo "$entry" | cut -d: -f6)
		# Somebody who never used it gets no new folders.
		[ -d "$home/.local/state/easycamilla" ] || continue
		echo "Turning EasyCamilla off for ${entry%%:*}"
		timeout -k 5 20 runuser -u "${entry%%:*}" -- env HOME="$home" XDG_RUNTIME_DIR="$dir" DBUS_SESSION_BUS_ADDRESS="unix:path=$dir/bus" \
			/usr/bin/easycamilla leave </dev/null 2>&1 || echo "That did not work. If there is no sound, choose your output in the sound settings, and unmute it."
	done
}
case "${1:-}" in
# An upgrade: dpkg gives a word, rpm the number of versions that stay.
upgrade | failed-upgrade | deconfigure | [1-9]) ;;
*) (leave) || true ;;
esac
