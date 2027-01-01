#!/bin/sh
# Checks that nothing gets louder, or is unmuted, without a choice of the user.
# Each case runs the real program in a container with its own PipeWire, so this
# never touches the sound of this computer. Needs Docker and Go.
# Usage: scripts/safety_test.sh [case...]    without a case: all of them
# BIN=<file> tests another build. JOBS is the number of cases side by side.
set -eu
cd "$(dirname "$0")/.."
case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) echo "no CamillaDSP for $(uname -m)" >&2; exit 1 ;; esac
go=internal/download/engine.go
version=$(sed -n 's/^const Version = "\(.*\)"/\1/p' $go)
line=$(grep "\"$arch\": *{base" $go)
name=$(echo "$line" | cut -d'"' -f4)
docker build -q -t easycamilla-safety --build-arg "ENGINE_URL=https://github.com/HEnquist/camilladsp/releases/download/v$version/camilladsp-linux-pipewire-$name" \
	--build-arg "ENGINE_SHA256=$(echo "$line" | cut -d'"' -f6)" scripts/safety >/dev/null
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
chmod 755 "$work"
mkdir "$work/app" "$work/out"
if [ -n "${BIN:-}" ]; then cp "$BIN" "$work/app/easycamilla"; else CGO_ENABLED=0 go build -o "$work/app/easycamilla" ./cmd/easycamilla; fi
cat > "$work/one" <<'END'
#!/bin/sh
# one <work> <repository> <case>
user=tester; case "$3" in package-*) user=root ;; esac
# By default, Docker forbids what closes CamillaDSP to other programs.
allow=SYS_PTRACE; [ "$3" != port-cannot-be-closed ] || allow=CHOWN
start=$(date +%s)
timeout 100 docker run --rm --init -u $user --cap-add $allow --memory 1g --memory-swap 1g --cpus 2 --pids-limit 400 -v "$1/app:/app:ro" \
	-v "$2/scripts/safety:/safety:ro" -v "$2/packaging:/packaging:ro" easycamilla-safety python3 -u /safety/cases.py "$3" > "$1/out/$3" 2>&1
code=$?
[ $code = 0 ] && echo "PASS  $3 ($(($(date +%s) - start)) s)" || { touch "$1/failed"; echo "FAIL  $3 (exit $code)"; }
[ $code = 0 ] && [ -z "${VERBOSE:-}" ] || sed 's/^/      /' "$1/out/$3"
END
[ $# -gt 0 ] || set -- $(python3 scripts/safety/cases.py)
printf '%s\n' "$@" | xargs -P "${JOBS:-6}" -I{} sh "$work/one" "$work" "$PWD" {}
[ ! -e "$work/failed" ] || { echo "FAILED"; exit 1; }
echo "all passed"
