# EasyCamilla

![AI-assisted: Claude Code](https://img.shields.io/badge/AI--assisted-Claude%20Code-D97757) [![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

You have a ready-made correction for your room, speakers or headphones: an export from [Cavern QuickEQ](https://github.com/VoidXH/Cavern), a text file with EQ filters, or WAV files with filters. EasyCamilla puts it to work on a Linux desktop with [CamillaDSP](https://github.com/HEnquist/camilladsp), without you writing a configuration file. Drop the files on the window and choose "Import and apply". Then press Space to hear what the filters do.

![The main window, with the filters on](Supporting-Docs/screenshots/on.png)

Both sides of the comparison play equally loud. Correction filters usually make the sound softer, and the louder version tends to win a listening test even when it isn't better.

The filters work on everything your computer plays, and they stay on when you close the window. Your volume keys keep working. If a choice of yours would make the sound much louder, EasyCamilla says by how much and asks first.

> **AI disclosure.** Claude Code, Anthropic's AI coding assistant, wrote most of this project. A person directed the work, made the design decisions and listened to the result on one laptop. The code has unit tests and live audio tests, but it is young. Keep the volume low the first time.

EasyCamilla is an independent project. It is not part of Cavern or CamillaDSP.

## What it can't do

- It plays stereo only. Surround exports are refused, and so are outputs with more than two channels: choose a stereo profile for those in your sound settings.
- It reads three things: the export that Cavern QuickEQ makes for CamillaDSP, text files with EQ filters, and WAV files with filters (FIR, also called impulse responses).
- Filters in WAV files, also those of Cavern, are made for one sample rate. If your audio system runs at another one, EasyCamilla converts them. If you can choose, export at the rate of your system, usually 48 kHz.
- It takes a text file as a whole or not at all. If a line needs something it can't do exactly, such as mixing channels, plugins or formulas, it names the line and stops.
- It doesn't measure rooms or edit filters. Cavern does the first, and [CamillaGUI](https://github.com/HEnquist/camillagui-backend) is the tool for the second.
- While the filters run, other programs can't control or monitor the CamillaDSP that EasyCamilla started. Where your system doesn't allow that protection, the window and `easycamilla doctor` say so.
- Sound arrives about a tenth of a second later. You won't notice with music, but you might with video or games.

## Install

You need a recent Linux desktop with PipeWire and working Vulkan graphics. The filters have run on Ubuntu 24.04, Debian 13, Fedora and Arch. The window has only been tried on Debian with Cinnamon.

There are no downloads yet, so you have to build the packages yourself. With [Go](https://go.dev/dl/) installed:

```sh
git clone https://github.com/thinkbig1979/easycamilla
cd easycamilla
scripts/package.sh
cd dist
```

Then install the one for your system:

| System | Command |
| --- | --- |
| Ubuntu, Debian, Mint | `sudo apt install ./easycamilla_0.1.0_amd64.deb` |
| Fedora | `sudo dnf install ./easycamilla-0.1.0-1.x86_64.rpm` |
| Arch | `sudo pacman -U easycamilla-0.1.0-1-x86_64.pkg.tar.zst` |
| Anything else | Unpack `easycamilla-0.1.0-linux-amd64.tar.gz` and run `./install.sh`. No password needed, and `./install.sh --remove` takes it out again. |

There are arm64 packages too, but nobody has run them yet.

Removing the package, or `./install.sh --remove`, turns the filters off and ends the start at login, for the users who are logged in. Your output is then muted if the sound without the filters is louder: turn the volume down and unmute it. Your profiles stay in `~/.local/share/easycamilla`.

Open EasyCamilla from your menu. If you don't have CamillaDSP, it offers to download the version it was tested with (4.1.3) from the CamillaDSP releases page.

## Use

1. Get your correction as files:
   - From Cavern QuickEQ, export for CamillaDSP. You get a `.yml` file and one WAV file per channel. Keep them together in one folder.
   - From Room EQ Wizard, AutoEq and other programs, take the text file with EQ filters, in the notation of Equalizer APO. It has lines such as `Filter 1: ON PK Fc 105 Hz Gain -3.5 dB Q 1.4`, or one long line that starts with `GraphicEQ:`. Room EQ Wizard gives one file per speaker: choose both together. A text file that includes others works too.
   - Or export WAV files with the filters: one stereo file, or one file for left and one for right. Impulse responses for Android (`.irs`) work too.
2. Drop the folder or the files on the window, or press Ctrl+O and choose them. EasyCamilla keeps its own copy.
3. Choose "Import and apply", and play some music.

EasyCamilla takes left and right from the last word of the file names: L, R, FL, FR, left or right. If the names don't say it, you choose. A single filter with one channel, as many headphone corrections have, is used for both sides after you confirm that.

Before you judge anything, click "Change" next to the output name and play the two test beeps. If left and right are swapped, each speaker gets the other one's filter. The same dialog lets you move the sound to another device while the music plays. That never makes it louder: a device that is set higher is turned down first, and a mute stays.

Space switches between the filters and the original sound. F1 shows the other keys. To have your last profile come on when you log in, open Setup at the bottom of the window.

Everything also works from a terminal: see `easycamilla help`. `easycamilla toggle` is handy for a keyboard shortcut of your desktop.

## No sound?

EasyCamilla mutes your normal output when something goes wrong, and when you log out with the filters on, because the unfiltered sound can be a lot louder. Open the window: it says what happened, with a button to solve it. Or turn the volume down, then unmute the output in your sound settings.

In a terminal, `easycamilla status` says the same. `easycamilla restore` puts your normal output back after a crash, muted, and `easycamilla doctor` checks whether your computer has everything it needs.

## Development

```sh
go build -o bin/easycamilla ./cmd/easycamilla
go test ./...
```

`scripts/safety_test.sh` checks that nothing gets louder or is unmuted without your choice. It runs the real app in Docker, with a PipeWire of its own, and takes about a minute.

The live tests run the real app on virtual outputs, so you hear nothing. They do move your default output for about a minute, and refuse to start while something is playing. They need a Cavern export, and Python with numpy, scipy, PyYAML and websockets:

```sh
scripts/live_test.py sound <export folder>      # also: recovery, window, output
scripts/distro_test.sh ubuntu:24.04 <export folder>   # a package, in Docker
```

[spec.md](spec.md) explains the design and the measurements behind it.

## License

[MIT](LICENSE). The packages list the licences of the libraries inside.
