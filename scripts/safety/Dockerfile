# PipeWire in a container, for scripts/safety_test.sh. No sound device needed.
FROM ubuntu:24.04
ARG ENGINE_URL ENGINE_SHA256
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get -qq update && apt-get -qq install -y --no-install-recommends ca-certificates curl dbus procps python3 python3-websockets \
	pipewire pipewire-bin pipewire-pulse wireplumber pulseaudio-utils >/dev/null \
	&& useradd -m tester && mkdir -p /run/user/1 && chown tester /run/user/1
USER tester
ENV XDG_RUNTIME_DIR=/run/user/1 HOME=/home/tester PATH=/app:/usr/bin:/bin
RUN dir=$HOME/.local/share/easycamilla/engine/tested && mkdir -p $dir && curl -fsSL "$ENGINE_URL" -o /tmp/e.tar.gz \
	&& echo "$ENGINE_SHA256  /tmp/e.tar.gz" | sha256sum -c - && tar -C $dir -xzf /tmp/e.tar.gz camilladsp && rm /tmp/e.tar.gz
