#!/bin/sh
# Installs a package from dist/ in a clean container, and runs the filters on
# a PipeWire inside it. Usage: scripts/distro_test.sh <image> <Cavern export folder>
set -eu
cd "$(dirname "$0")/.."
exec timeout 600 docker run --rm --memory 2g --memory-swap 2g --pids-limit 500 -v "$PWD/dist:/dist:ro" -v "$2:/export/Laptop desk:ro" "$1" sh -euc '
case "$(. /etc/os-release; echo "$ID")" in
ubuntu|debian) export DEBIAN_FRONTEND=noninteractive; apt-get -qq update; apt-get -qq install -y --no-install-recommends /dist/*_amd64.deb ca-certificates dbus >/log 2>&1 ;;
fedora) dnf -q -y install --setopt=install_weak_deps=False /dist/*.x86_64.rpm dbus-daemon util-linux >/log 2>&1 ;;
arch) pacman -Sy --noconfirm >/log 2>&1; pacman -S --noconfirm --needed dbus >>/log 2>&1; pacman -U --noconfirm /dist/*x86_64.pkg.tar.zst >>/log 2>&1 ;;
esac || { tail -30 /log; exit 1; }
useradd -m tester; mkdir -p /run/user/1; chown tester /run/user/1
cat > /test.sh <<"END"
export XDG_RUNTIME_DIR=/run/user/1 HOME=/home/tester
step() { printf "%s: " "$1"; shift; if "$@" >/tmp/o 2>&1; then echo ok; else echo FAILED; cat /tmp/o; exit 1; fi; }
has() { text="$1"; shift; "$@" 2>&1 | tee /tmp/h | grep -q "$text" || { cat /tmp/h; return 1; }; }
pipewire >/tmp/pw.log 2>&1 & sleep 1; wireplumber >/tmp/wp.log 2>&1 & pipewire-pulse >/tmp/pp.log 2>&1 & sleep 3
. /etc/os-release; echo "== $PRETTY_NAME, $(pipewire --version | tail -1)"
step "menu entry and icon" test -f /usr/share/applications/easycamilla.desktop -a -f /usr/share/icons/hicolor/48x48/apps/easycamilla.png
step "version" has "EasyCamilla 0" easycamilla version
easycamilla doctor | grep -v "^ok" | head -4
step "download CamillaDSP" easycamilla install-engine
step "CamillaDSP works with this PipeWire" has "ok  *CamillaDSP supports PipeWire" easycamilla doctor
pactl load-module module-null-sink sink_name=speaker rate=48000 channels=2 >/dev/null; pactl set-default-sink speaker
mkdir -p ~/.config/easycamilla; echo "{\"output\":\"speaker\",\"allow_virtual\":true}" > ~/.config/easycamilla/settings.json
step "import" easycamilla import "/export/Laptop desk"
step "apply" easycamilla apply laptop-desk
step "players are routed" has easycamilla_input pactl get-default-sink
step "bypass" has BYPASSED easycamilla toggle
step "filters on" has "FILTERS ON" easycamilla on
sleep 2.5
step "still running" has "dropouts: 0" easycamilla status
pactl set-sink-volume easycamilla_input 40%; sleep 1
step "volume acts on the output" has " 40%" pactl get-sink-volume speaker
kill -9 $(pgrep -x camilladsp); sleep 3
step "recovers from a crash" has "FILTERS ON" easycamilla status
step "off" easycamilla -y off
step "route restored" has speaker pactl get-default-sink
if pactl list short sinks | grep -q easycamilla; then echo "leftover sink: FAILED"; exit 1; fi
step "on again" easycamilla start
touch /tmp/ready; while [ ! -e /tmp/removed ]; do sleep .2; done
step "removal turns the filters off" has speaker pactl get-default-sink
step "and mutes the output" has yes pactl get-sink-mute speaker
if pgrep -x easycamilla || pgrep -x camilladsp; then echo "still running: FAILED"; exit 1; fi
echo "ALL OK"
END
command -v pgrep >/dev/null || { (apt-get -qq install -y procps || dnf -q -y install procps-ng || pacman -S --noconfirm procps-ng) >/dev/null 2>&1; }
su tester -s /bin/sh -c "dbus-run-session -- sh /test.sh" & test=$!
while [ ! -e /tmp/ready ] && kill -0 $test 2>/dev/null; do sleep .2; done
if command -v apt-get >/dev/null; then apt-get -qq remove -y easycamilla; elif command -v dnf >/dev/null; then dnf -q -y remove --setopt=clean_requirements_on_remove=False easycamilla; else pacman -R --noconfirm easycamilla; fi 2>&1 | tail -8
touch /tmp/removed
wait $test'
