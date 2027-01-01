# EasyCamilla

Use the room correction that [Cavern QuickEQ](https://github.com/VoidXH/Cavern) makes with [CamillaDSP](https://github.com/HEnquist/camilladsp) on Linux. Import the export, apply it, and press Space to hear the sound with and without the filters at the same loudness.

![The main window, with the filters on](Supporting-Docs/screenshots/on.png)

EasyCamilla is an independent project, not part of Cavern or CamillaDSP. It is new and has been used on one computer so far, so keep the volume low the first time.

## Install

You need a recent Linux desktop with PipeWire, and a stereo output. There are no downloads yet. Build the packages with `scripts/package.sh` (this needs Go), then choose the file for your system from `dist/`:

| System | Command |
| --- | --- |
| Ubuntu, Debian, Mint | `sudo apt install ./easycamilla_0.1.0_amd64.deb` |
| Fedora | `sudo dnf install ./easycamilla-0.1.0-1.x86_64.rpm` |
| Arch | `sudo pacman -U easycamilla-0.1.0-1-x86_64.pkg.tar.zst` |
| Other, or without a password | Unpack `easycamilla-0.1.0-linux-amd64.tar.gz` and run `./install.sh` |

Open EasyCamilla from the menu. If CamillaDSP is missing, it offers to download the tested version. `easycamilla help` lists the commands.

## Development

| Task | Command |
| --- | --- |
| Build | `go build -o bin/easycamilla ./cmd/easycamilla` |
| Unit tests | `go test ./...` |
| Live tests, without sound | `scripts/live_test.py sound\|recovery\|window <Cavern export folder>` |
| Packages | `scripts/package.sh` |
| Test a package in a clean system | `scripts/distro_test.sh ubuntu:24.04 <Cavern export folder>` |

The design is in [spec.md](spec.md).
