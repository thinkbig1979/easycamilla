# EasyCamilla: specification

**Version:** 0.3, core built. 0.2 replaced 0.1 (kept in `Supporting-Docs/spec/spec-v0.1.md`)\
**Platform:** any recent Linux desktop with PipeWire, CamillaDSP 4.1 or a later 4.x, same machine\
**Technology:** Go + GoWaku

## 1. Purpose

EasyCamilla is a simple way to use a ready-made correction with CamillaDSP: a Cavern export, or filters from any other program. It is not part of Cavern or CamillaDSP. The about text, the website and the package description say so, and the author of CamillaDSP is asked about the name before the first public release.

Cavern, for example, measures the room and exports correction filters. This app takes such files, applies them to the system through CamillaDSP, and lets you switch the filters in and out while you listen.

The whole workflow:

1. **Import:** drop the correction on the window.
2. **Apply:** press one button.
3. **Listen:** press Space to hear the sound with and without the filters.

### In scope
- Import the export that Cavern QuickEQ makes for CamillaDSP, text files with EQ filters, and WAV files with filters.
- Check them, apply them, and prove that they are active.
- Bypass them at matched loudness, without clicks.
- Keep a library of imports, such as "Laptop desk", and switch between them.

### Out of scope
- Filter editing, response graphs and YAML editing.
- Measurement and filter generation, which Cavern does.
- Audio playback, which your own player does.
- General CamillaDSP configuration, which CamillaGUI does.

### For whom
Anyone with a recent Linux desktop, not one particular computer. So:

- Nothing may depend on a device name, distribution, desktop or home folder.
- Requirements: PipeWire with WirePlumber and pipewire-pulse, the commands `pactl` (16 or later), `pacat`, `pw-link` and `pw-metadata`, the PipeWire build of CamillaDSP, and a stereo output. systemd only for starting at login, Vulkan only for the window.
- `easycamilla doctor` checks the requirements of the filters and says how to fix each one. The first-run setup shows the same list.
- Builds for amd64 and arm64.
- Before a public release: test the window on GNOME and KDE, and the sound on 44.1 and 96 kHz systems and on arm64. The licence is MIT. Set `MAINTAINER` (name and email) for the packages.

## 2. What Cavern exports

Based on the "Camilla laptop desk" export and Cavern's exporter source. The figures are those of the files of 2027-01-01, 16:15.

| File | Content |
| --- | --- |
| `Cavern QuickEQ result.yml` | One `Conv` filter and one pipeline step per channel |
| `Cavern QuickEQ result FL.wav`, `... FR.wav` | Mono FIR, 32-bit float, 48 kHz, 32,768 taps |

**CamillaDSP 4.1.3 rejects this file as exported**, for two reasons:

- It has no `devices` section. It is a fragment, not a complete configuration.
- It uses the old `channel: 0` field. Current versions require `channels: [0]`.

The app fixes both in its own generated configuration and never changes the export.

Other facts that shape the design:

- **The filters lower the level.** Loudness-weighted gain is -6.6 dB (FL) and -5.5 dB (FR), -6.0 dB combined. An unmatched bypass would be 6 dB louder.
- **Some frequencies are boosted.** The highest gain is +4.5 dB (FL, at 44 Hz) and +0.5 dB (FR, at 161 Hz). The app lowers both paths by 4.5 dB, so without the filters the sound is about 10 dB louder.
- **CamillaDSP does not compare the WAV sample rate with the engine rate.** A mismatch would shift the correction to the wrong frequencies without an error.
- Cavern's export for CamillaDSP contains FIR filters only.
- Cavern may add a `Delay` filter, in samples, for a channel.

## 3. User interface

One window, no navigation. Secondary functions open as dialogs.

```text
+------------------------------------------------------------+
|  Laptop desk                         * Running  48 kHz     |
|  FIR, 2 channels, imported today 11:17                     |
|                                                            |
|        +--------------------+--------------------+         |
|        |     FILTERS ON     |     BYPASSED       |         |
|        +--------------------+--------------------+         |
|                     Space to switch                        |
|                                                            |
|  [x] Match loudness  (bypass -6.0 dB)      Clipping: none  |
|------------------------------------------------------------|
|  Library                                       [Import...] |
|   > Laptop desk       FIR  2 ch  48 kHz        Active      |
|     Living room v2    FIR  2 ch  48 kHz       [Apply]     |
+------------------------------------------------------------+
```

### Main control
- Two large segments, **Filters on** and **Bypassed**. The active one is filled, so the state reads at a glance.
- Space switches. `easycamilla toggle` does the same, for a shortcut of the desktop.
- The control shows the state read back from the engine.

### Cues on screen
- A bar at the bottom shows the keys that work at that moment. A key that does nothing is not shown.
- F1 shows all keys and a few tips.
- Every state that needs the user has a notice with what is wrong and what to do: output muted, output unplugged, another output selected, filters stopped, no sound after a logout or a crash, empty library. The terminal gives the same text.
- Closing says that the filters stay on. "Turn off" is always visible while they run.
- After a mouse click, Space still switches. Only after Tab does it press the focused button.
- The `listen` screen in the terminal follows the same rules.

### Import
- Drop the files or the whole folder anywhere on the window, or use **Import**.
- One dialog shows the name (default: the name of the file, or of the folder for a Cavern export), which file goes left and right, and the check results in plain words. Its buttons are **Import and apply**, **Import only** and **Cancel**.
- Left and right are never guessed. If the files do not say it, the dialog asks, and the import buttons work after the answer. With clear names, a button swaps the sides. The terminal asks the same, and `-left` and `-both` answer it in a script. The library itself refuses an import without the answer.

### Library
- Each row offers Apply, Rename, Replace with a new version, and Remove. Remove asks first. A replacement can be of another kind, and asks the same questions as an import.
- Re-importing keeps the previous version, so you can return to it. The row of the active profile shows the version that plays.

### First-run setup
- At every start the app checks the computer, the same checks as `easycamilla doctor`. If something is missing, a notice leads to the setup dialog, which says how to solve it. "Setup" at the bottom opens it any time.
- **Install CamillaDSP** downloads the one version we test with from its official page, verifies the checksum and puts it in the folder of the app. No password, and a CamillaDSP that is already there is left alone. Ours is used first.
- The output is the default output at the first start. "Change" next to its name opens the output dialog.

### Output dialog
- Lists the connected devices by the name on their connector, such as Speaker. Devices without a left and right channel, or with more than two channels, are shown but cannot be chosen.
- Choosing a device works while music plays, and while the old one is unplugged. Players are silent for about 0.3 s. If the new device does not work, the old one is used again.
- A change never makes the sound louder: the new device gets its own volume or the current one, whichever is lower, and a mute stays.
- Two test buttons: one beep on the left, two on the right, at -26 dBFS. They go through the filters if those are on.

## 4. Import

### 4.1 Accepted input

| Input | Handling | Release |
| --- | --- | --- |
| Cavern CamillaDSP export (`.yml` + WAV) | Main route | 1 |
| One stereo WAV file, or two mono files with the same rate | Left and right from the last word of the names (L, R, FL, FR, left, right, in any case). Channel 1 of a stereo file is left. Not clear: ask | 2 |
| One mono WAV file | Ask if it is for both sides. Refused if its name says one side | 2 |
| `.irs` file, for convolvers on Android | The same as `.wav`: it is a WAV file with another name | 2 |
| Text file with EQ filters (`.txt`) | Converted to one FIR per side, see 4.4 | 2 |
| Two text files, one per speaker | Left and right as with two WAV files. This is what Room EQ Wizard gives | 2 |
| One text file whose name says one side | Refused, unless it has a `Channel` line: then it says itself what it does | 2 |

In a folder, a `.yml` file goes first, because it says how the WAV files next to it are used. Then comes a text file with at least one command, and then WAV files. A text file that includes all the others goes first, and two text files that are clearly left and right are a pair. If a folder or a drop holds more than one correction, such as the results of AutoEq for one headphone, the app does not choose. It lists them, with the sample rate of each WAV file and which one fits the system, and asks for one of them. A table (`.csv`) is refused: it can be a measurement as well as a correction, and a measurement used as a correction can be loud.

If a file contains anything the app cannot carry over exactly, the import stops and names it. Nothing is dropped silently. Files that could have been part of the correction and are not used, such as a text file in which all filters are switched off, are listed with the reason. That holds for a folder or several files, not for one file that the user chose.

If two names look the same on screen, they get a number. A long name keeps its end, because the side is there. In the terminal, `-left` and `-both` without a question to answer are an error.

### 4.2 Steps
1. Parse the file. Accept both `channel: n` and `channels: [n]`.
2. Keep filter order and every parameter as exported.
3. Find the WAV files relative to the YAML file.
4. Run the checks in 4.3.
5. Copy the originals to the library with SHA-256 checksums. Later changes in Downloads cannot affect the system.

Corrections other than a Cavern export are stored twice: the files of the user, untouched, in `original/`, and what we made of them in a folder named after the sample rate. That is a `.yml` as Cavern writes it, with one mono WAV per side in 64-bit float, so nothing is rounded. Everything after the import sees one kind of profile, and an update of the app does not change the sound of a stored one.

### 4.3 Checks

| Check | On failure |
| --- | --- |
| All referenced files exist and are readable | Block |
| WAV has samples, all finite, not all zero | Block |
| All files of an import together are at most 64 MB, a `.yml` or text file 4 MB, and the filters of one side 6 seconds and 1,048,576 samples, at 8 to 768 kHz | Block |
| Files are regular files in the folder of the main file or below it. This is checked before they are read | Block |
| WAV without `.yml`: the sum of the samples lies between -100 and +100 dB | Block |
| WAV sample rate equals the rate of the audio system | Convert, see 4.5, and say so |
| Channel count and indexes fit the system | Block |
| Labels agree with indexes (FL = 0, FR = 1) | Block |
| Every output channel has a filter | Warn |
| Highest gain at any frequency is 0 dB or lower | Add the needed attenuation to both paths, and say so |
| CamillaDSP accepts the generated configuration (`ValidateConfig`) | Block, show the engine's message |

Gain at or below 0 dB does not exclude every overload, since peaks depend on the music. The app therefore also shows the engine's clipped-sample count.

### 4.4 Text files with EQ filters

The notation is that of Equalizer APO, which other programs write too. Our reader is written from the public reference of that notation and the Audio EQ Cookbook, not from the source of that program, which has another licence.

**Read:** `Preamp`, `Filter` (PK, PEQ, Modal, LP, LPQ, HP, HPQ, BP, NO, AP, LS, LSC, HS, HSC), `Channel` (L, R, 1, 2, all), `Delay`, `GraphicEQ`, `Convolution`, `Include`, and `Device: all`.

- Several preamps and delays add up. Each delay is rounded to a sample.
- Defaults: Q 0.7071 for LP, HP and BP, Q 30 for NO, and a slope of 0.9 (10.8 dB) for a shelf. `Fc` is the centre of a shelf, except for LS and HS with a slope or a Q: then it is the corner.
- A frequency such as `1.250`, with a dot before exactly three last digits, is 1250 Hz, because Room EQ Wizard writes thousands like that in some countries. `1,250` can mean two things, so it is refused. The dialog says what was read.
- Units can be in any case, such as `db`.
- `Convolution` takes a WAV file from the folder of the text file, or from a folder in it. The system itself refuses a path that leaves it, also through a symbolic link. The channels of the file are dealt out over the selected sides.

- `GraphicEQ` gives gains at frequencies, in any order. Between two points the gain in dB is a straight line on a logarithmic frequency scale, and it is flat outside them. Gains below -100 dB count as -100 dB. A dot is always a decimal mark here.

**Refused, with the line number and the reason:** Copy, Device (other than all), Stage (other than post-mix), conditions, formulas, plugins, loudness correction, IIR coefficients, another channel than left and right, a command in the wrong capitals, an unknown word in a filter, a value that is missing or not a number, a frequency at or above half the sample rate, and a shelf with `BW`. Equalizer APO skips a line that it cannot read. Here nobody must hear half a correction.

**Two files, one per speaker.** Each file works on its own speaker. So `Channel: all` changes nothing there, and another `Channel` line is refused. The library stores which file is for the left speaker, because filters for another sample rate are made later, and nobody is asked then. Files from two folders are fine, unless they name two different files with the same name.

**Include.** A file can include `.txt` files from its own folder or below it, with the same guard as `Convolution`. Channels that are selected before the `Include` line hold in the included file. The dialog says which files each side uses, an error names the file and the line, and the library keeps a copy of every file. A file that includes itself, also through another one, is refused. The public reference leaves three cases open, and programs can differ there, so they are refused:

- Lines after an `Include` whose file chose other channels, without a new `Channel` line in between.
- An included file that chooses another channel, while it is included for one side.
- `Include` or `Convolution` in an included file from another folder: it is not clear from which folder that name counts.

**Listed in the dialog and the terminal:** lines without a command, commands that are switched off with `#`, and filters that are `OFF`. If all of them are, the import says that no filter is switched on.

**From text to FIR.** An impulse goes through all filters of a side in 64 bits, then through the convolution files, the curves and the preamp. The order of the lines makes no difference, because nothing mixes the sides. The FIR is as long as needed: what is cut off sums to less than -110 dB, which bounds the error at every frequency. The limit is 5.5 s; a filter that needs more is refused as too narrow. Filters that raise and lower the sound by more than 180 dB on the way are refused, because too few digits are left. Delays stay a separate filter.

**Curves.** All curves of a side become one minimum-phase FIR, so without extra delay. A curve has corners, which no FIR follows exactly. The app takes the shortest of four lengths, 0.7 to 5.5 s, that stays within 0.1 dB of the curve from 10 Hz to 20 kHz, as far as the curve is not more than 60 dB below its top. It accepts up to 1 dB with the longest one, and refuses a curve that is steeper. Equalizer APO uses 16,384 samples and fades them out, which smooths steep curves in the bass. Calculated with that length and fade, the curve of a real export is 1.4 dB off between 20 and 50 Hz. Ours is 0.08 dB off. So the bass can differ a little from that program.

**Sample rate.** A text file works at every rate. Only a delay in samples then lasts another time, and the dialog says so. Its `Convolution` files are converted as in 4.5, the rest is calculated at the new rate. The import makes the FIRs for the rate of the audio system. If that is another one later, the library makes them when the filters are turned on, and stores them next to the first ones, or changes nothing if that fails. The background process answers other requests meanwhile, also at an automatic start, and a later "off" wins.

**Accuracy**, against scipy at 44.1, 48, 96 and 192 kHz: -110 dB or better for each type of filter, relative to its highest gain. The filters of CamillaDSP itself differ by -110 dB or less. Curves: 0.1 dB, and the same phase as an independent calculation with 4 million points.

**Limits:** 4 MB and 20,000 lines for all files together, 32 `Include` lines, 8 files deep, 100 filters per side, 16 curves with 20,000 points, 8 convolution lines, 100 dB for one value, and 5 s or 1,000,000 samples of delay.

### 4.5 Filters at another sample rate

WAV filters, also those of a Cavern export and those in the library of an earlier version, are converted if the audio system runs at another rate. At their own rate, they play as they were stored, byte for byte. The user has nothing to do for it. The dialog, the terminal and the library tell it.

- **Method:** a windowed sinc (Kaiser, 120 dB), worked out at the exact times of the new samples, with the gain scaled by the ratio of the rates. Always from the stored filters, never from an earlier conversion.
- **Accuracy:** within 0.01 dB, and the same phase, from 10 Hz to 90% of half the lowest rate: 20 kHz for 44.1 kHz. Tested against scipy for seven pairs of rates; the largest error was 0.002 dB.
- **Above that** the filter falls to silence at half the lowest rate. So a filter of 44.1 kHz on a system of 96 kHz lets nothing through above 22.05 kHz.
- **Time:** the filter starts about 1.9 ms later, the same whole number of samples on both sides, so that nothing of its start is lost. The bypass path gets the same delay by the rule in 5.5. All filters of a side become one. A delay in samples keeps its time exactly: the fraction of a sample goes into the filter. In a text file, each delay is rounded to a sample at the new rate.
- **Limits:** 6 seconds at the old rate, and 1,048,576 samples per side at the new one. Silence at the end does not count. A longer filter is refused.
- **Level:** headroom, loudness matching and the figures in questions come from the converted filter, which can peak a little higher between the old samples.
- **Library:** one more folder in the version, which never replaces a folder of the export.

## 5. Signal path and bypass

### 5.1 Two parallel paths

The app generates the complete CamillaDSP configuration. It sends the audio through a filtered and an unfiltered path, and opens one at a time:

```text
             +-> Cavern filters ------> fader Aux1 -+
input -> split                                      sum -> output
             +-> loudness trim, delay -> fader Aux2 -+
```

Switching mutes one fader and unmutes the other. The configuration does not change, and the filters keep running.

### 5.2 Why not the `bypassed` property

Both methods were tested on CamillaDSP 4.1.3 with the laptop desk filters, a 60 Hz + 997 Hz signal and file output. "Click" is the highest level above 6 kHz at a switch; the steady signal measures -125 dBFS there.

| Method | Click | Side effect |
| --- | --- | --- |
| Pipeline `bypassed`, pipeline rebuilt | -52 to -36 dBFS | Filter state is lost |
| Faders, no ramp | -43 to -34 dBFS | None |
| Faders, 20 ms ramp | -80 to -77 dBFS | Short dip |
| Faders, 100 ms ramp | -93 to -90 dBFS | Longer dip |

In the same test the filtered path matched an independent convolution to -152 dB, and the unfiltered path matched the input plus trim to -146 dB. Both are far below audibility.

**Decision:** faders with a ramp. The proof repeated the test through PipeWire with many more switches: the highest click was -69 dBFS at 20 ms, -75 dBFS at 40 ms and -79 dBFS at 60 ms. The default is 40 ms, with a dip of about 30 ms.

### 5.3 Switching rules
1. Mute the open path first, then unmute the other. If the second command fails, the result is silence, not a level jump.
2. Read back with `GetFaders`, then update the screen.
3. Handle one switch at a time. On rapid presses, the last one wins.
4. If both paths are open, mute Aux2 at once. In the test, both open measured 7 dB above the filtered path alone.

CamillaDSP starts with all faders open, so the engine must start with `--mute2`. That also makes "filters on" the state after any restart.

Aux1 and Aux2 are reserved for the app. The main volume stays yours; the app changes it only for the short fade in section 6.

### 5.4 Loudness matching
- On by default, because the louder option tends to sound better regardless of quality.
- The app calculates the trim from the filters: gain over 20 Hz to 20 kHz on a pink spectrum with K-weighting, as power averaged over the channels. For the laptop desk export of 2027-01-01, 16:15, it is -6.0 dB.
- The same trim applies to every channel. Level differences between channels are part of the correction.
- A manual offset of up to 6 dB either way is available. An offset that raises the bypass level asks for confirmation. Bypass is never louder than the original sound.
- Turning matching off shows the expected jump ("Bypass will be 6.0 dB louder") and asks for confirmation, also while the filters are off. A profile with a larger jump than the confirmed one asks again. At an automatic start nobody can answer, so then matching goes on again.

### 5.5 Time alignment
Conv filters whose main peak is delayed by more than 1 ms, such as linear-phase filters, get a matching delay in the unfiltered path. It uses the smallest delay among the channels. The laptop desk filters peak within 7 samples and need none.

## 6. Applying a profile

1. Recheck the library checksums.
2. Generate the configuration and validate it with the engine.
3. Fade out with the main fader.
4. Send it with `SetConfig`.
5. Read it back until it matches what was sent. Ignore defaults that the engine fills in.
6. Set filters on and bypass muted, and confirm with `GetFaders`.
7. Restore the previous main volume and mute state with a fade.
8. Confirm that the engine is running and the clip counter is not rising.
9. Save the file and make it the engine's start-up configuration.

If steps 4 to 6 fail, the app returns to the previous profile and reports why. If that also fails, output stays muted. Only one apply runs at a time.

The previous profile stays one click away.

## 7. System integration

- **Background process:** `easycamilla daemon` owns the audio route and CamillaDSP, so correction continues after the window closes. The window and the command line send it requests over a private socket. `easycamilla service install` starts it at login, as a systemd user service. It ends by itself when the filters are off.
- **CamillaDSP is closed to other programs:** its WebSocket listens on `127.0.0.1`, without a password, and accepts any configuration. So every program on the computer could make the sound louder, or write a file in the user's name. Right after the app is connected, it closes the port: it borrows the listening socket of CamillaDSP, which is its own child process, and ties it to a network device that does not exist. From then on, other programs can neither control nor monitor this CamillaDSP. If another program connected before that, the engine starts again, at most three times. One that resets its connection in those few milliseconds leaves no trace: a change of the sound is repaired, but a file it wrote stays. If our own connection is lost, the engine starts again too, because nobody can connect any more.
  This needs Linux 5.7 or later, and a system that lets a program look into the programs it started. Where that is impossible, the filters run, and `easycamilla doctor`, `easycamilla status` and the window say that CamillaDSP is open to other programs. Tested on Debian 13 and in containers on its kernel, not on the kernels of Ubuntu, Fedora and Arch.
- **Versions:** a request and its answer carry the version of the protocol. After an upgrade, the background process of the old version keeps the filters on. The first request that changes something ends it, as a logout does, and the new one takes over with the filters on. Looking at the status changes nothing.
- **Recovery:** every second the process compares CamillaDSP and the audio route with what they should be. After a crash, or a change by another program, it restarts CamillaDSP with the filters on; players are silent meanwhile. After four failures within a minute it stops, with the normal output muted.
- **Logout:** the output is muted at the volume the user had, and unmuted once the filters run again. Until then, the window and `easycamilla status` say why there is no sound and what to do.
- **Removal:** the deb, rpm and Arch packages turn the filters off before they are removed, for each logged-in user, and remove the start at login. Users who are not logged in keep the start at login, which then does nothing, and an output that was muted at their logout. The output is muted if that is louder. An upgrade changes nothing. `install.sh --remove` does the same.
- **Audio route:** player -> virtual input -> CamillaDSP -> output device. The backend is PipeWire, for which CamillaDSP publishes a build. The app creates the virtual input and links the ports itself.
- **Playback buffer:** CamillaDSP's PipeWire backend starts with an empty buffer, so one late block causes an audible 21 ms gap. The proof measured this. Linking the output 80 ms after the input leaves a reserve; total delay is then 107 ms. `target_level` does not help, because it only steers rate adjustment.
- **Dropouts:** the app counts "buffer empty" messages from the engine and shows them.
- **No feedback:** the app refuses a route where CamillaDSP captures its own output.
- **Sample rate:** the engine runs at the filter rate, which must be that of the audio system. Audio at other rates, such as 44.1 kHz music, is resampled before the filters.
- **Existing configuration:** never read and never overwritten.
- **Off switch:** "Turn off" restores the normal audio route, under the exit rules below.

### Volume and mute

**Nothing but a choice that the user confirmed, with the right figure, makes the sound louder or undoes a mute.** When in doubt, the sound is muted, with a message that says how to get it back.

1. **A device that takes over the sound** gets the lowest volume of both, per channel, and is muted if either one is. This holds for a change of output, for turning the filters on on another device than the one that played, and for a device that was unplugged. In the first 2 seconds after a device returns, a change on the device counts as its own, so it can only get softer.
2. **An automatic start** (login, a restart of PipeWire, an output that connects later) looks at what the user hears at that moment:
   - Music plays on another output, and the app did not mute that output itself: rule 1. A player that is paused does not count.
   - Otherwise the chosen output keeps its own volume, but never above the last one it had with the filters on, and a mute from that time stays. So a laptop speaker that is always soft or muted does not do the same to a good DAC at each login.
   - An output that has no last volume yet, such as one that was chosen while the filters were off, takes the lowest volume of both.
   - The first one after version 0.1.0 lowers the volume to what was heard: that version applied the volume twice, so 50% sounded like 25%. This happens once.
3. **A confirmation is for one figure.** If the sound would get more than 1 dB louder than the question said, because something changed meanwhile, the app asks again.
4. **A mute by the app** is lifted when the filters are on again. Once the user unmutes the output, a later mute is theirs and stays. The app notices this while it runs, its window is open, or a command is used.
5. **A volume or mute that the output refuses** is tried again every second, and shown until it works.

6. **An automatic start is never louder than what the filters played last.** At another sample rate, a correction can need less headroom, and then everything gets louder: a boost above 24 kHz exists at 96 kHz, and not at 48 kHz. The app stores the level that really played with the last profile. If an automatic start would be more than 1 dB louder, both paths are lowered by the difference, so loudness matching stays right. The window and `easycamilla status` say so, with a way to end it.
   - It lasts over further automatic starts, and ends when the user applies a profile. From a sound that is held softer, that is louder, so it asks, with the real figure.
   - An automatic start never raises the stored level, also not within that 1 dB.
   - A start by hand without running filters compares with that level too, and asks if it would be more than 3 dB louder. Only an "off" that gave the user the louder original sound, after they agreed to that figure, sets the level to that of the original sound. If nothing was asked, or the output was muted, or the filters only waited for it, the stored level stays.
   - A lower level is stored before the sound starts, a higher one after it. So after a crash the lower one counts.
   - A version that stored no level could only play at the rate of the import, so the level at that rate counts.
7. **The volume counts once.** It is on the device. The virtual output must not apply it too, which PipeWire does by default: the sound would be softer than the app knows, and turning off louder than the question says. The app turns that off, reads it back, and does not start if it is still on.

A change to a profile that is up to 3 dB louder needs no confirmation. `scripts/safety_test.sh` records the sound at 50% and 30% volume, and compares it with the figure in the question.

### Leaving the filtered route

Without the filters and the app's volume, the same music can be far louder: the review measured jumps of 10 to 41 dB. So:

1. **Chosen by the user:** the volume stays as it is, because it is set on the device. If sound will get louder, the app says by how much and asks for confirmation. Players return to the chosen output. That is another device only if the chosen output was not the default one at the start; then the figure includes the difference in volume, and a mute goes along.
2. **Anything else** (engine crash, error, closed terminal, recovery): the normal output returns muted, with a message. After a restart of PipeWire, each output that becomes the default is muted as soon as it appears, however long PipeWire was away, until the filters are back. The test allows 0.15 s for that. An unmute by the user holds.
3. PipeWire ignores changes of volume and mute on a sleeping output, without an error. The app wakes the output with a moment of silence, and reads every change back. If an output cannot be muted, players stay on the silent virtual input.
   The volume itself is always on the device: the app copies it between the virtual input, which the volume keys act on, and the output.
4. The output must be a real device with two channels. An effect such as Easy Effects as output could feed sound back into the input.
5. The engine's `volume_limit` is 0 dB, so the volume control of CamillaDSP cannot raise the level, also where its port could not be closed.

### Problems the user may see

| Situation | Behaviour |
| --- | --- |
| Engine stopped or connection lost | Silence, then the filters come back by themselves. The status shows the last problem |
| Output device unplugged | Say so, stay silent, resume when it returns |
| Filters turned on by hand, and the chosen output is gone. On many laptops, the speaker disappears when something is in the headphone jack | Ask: "Speaker is not connected. Your sound now goes to Headphones. Use the filters there?" |
| Output not connected at login | Say so, and where the sound goes meanwhile, without the filters |
| Another program changed the configuration, where the port could not be closed | The app owns this CamillaDSP, so it restores its own configuration and says so |
| Clipping | Show the count |
| Background process killed | The engine stops with it. Players stay silent until the filters start again or the normal sound is restored. The window and `easycamilla status` offer both, and the service restores by itself |

## 8. Architecture

| Package | Responsibility |
| --- | --- |
| `importer` | Parse Cavern exports, text files and WAV filters, and make one FIR per side |
| `fft` | Fourier transform |
| `analysis` | Peak gain, loudness trim, filter delay |
| `library` | Stored originals, checksums, versions |
| `generator` | Profile + system settings -> full configuration. Pure function |
| `engine` | WebSocket client |
| `session` | Runs the engine: apply, switching, state readback, recovery |
| `daemon` | Background process, settings, requests from the window and command line |
| `system` | Audio route, volume and mute |
| `ui` | GoWaku window, no logic of its own |

All packages except `ui` work without a window, so a small command-line tool can exercise them and the UI toolkit can be replaced.

WebSocket commands used: `GetConfigJson`, `ValidateConfig`, `SetConfig`, `GetFaders`, `SetFaderMute`, `GetClippedSamples`.

Library: `~/.local/share/<app>/profiles/`. Settings: `~/.config/<app>/`. The app works offline and sends no telemetry.

GoWaku is at version 0.4, and its roadmap lists real Linux GPUs, GNOME and KDE as untested. This interface needs only buttons, a list, dialogs and file drop, so the risk is smaller than in version 0.1. Test file drop and shortcuts on the target desktop before building the UI.

## 9. Build order

1. **Proof on the real system (command line): built.** `cavernproof` imports the laptop desk export, routes players through CamillaDSP and switches by keypress. The user confirmed it by ear. `easycamilla` replaces it.
2. **Core: built.** Importer, checks, generator, library with versions, apply with rollback, recovery, background process and command line. `scripts/live_test.py` tests it on PipeWire without sound.
3. **Window: built.** Main control, import dialog, library with versions, setup with the CamillaDSP download, start at login. Output dialog with test tones.
   **Packages: built.** `scripts/package.sh` makes deb, rpm, Arch and tar.gz files for amd64 and arm64. `scripts/distro_test.sh` installs them in clean containers and runs the filters there: Ubuntu 24.04, Debian 13, Fedora and Arch pass, with PipeWire 1.0 to 1.6.
   **Safety: tested.** `scripts/safety_test.sh` checks the rules for volume and mute in section 7 with the real program, in containers with their own PipeWire.
4. **After the first release:** see the roadmap in section 12.

### Not built yet

Earlier versions of this document promised these:

- A watched folder that offers each new Cavern export.
- A global shortcut of our own.
- The state "Switching" in the window, and "Unknown" if the engine does not answer. The terminal has "Unknown".
- A warning if another CamillaDSP runs.
- An offer of 3 dB more attenuation when the sound clips.
- Reading the devices from an existing CamillaDSP configuration.

## 10. Acceptance criteria for release 1

- The unmodified laptop desk export goes from drop to playing in at most three actions.
- The filtered output matches an independent convolution of the same input to -120 dB or better, per channel.
- Left and right are verified with a different signal in each channel.
- With matching on, filtered and bypassed pink noise differ by at most 0.5 dB in loudness.
- 100 switches during playback: no dropout, no click above -70 dBFS on the 5.2 test signal, and the screen always agrees with `GetFaders`.
- Rapid presses never leave both paths open.
- A missing WAV and a corrupt WAV are each blocked with a clear message. A 44.1 kHz filter on a 48 kHz system plays with the same gain per side.
- Killing the engine during an apply ends in the previous profile or silence, never in an unreported state.
- After a reboot the last profile is active, with filters on.
- The files in the export folder are unchanged.

## 11. Decisions

Confirmed by Edwin on 2027-01-01:

1. CamillaDSP runs on the same computer as the app.
2. The Cavern filters are the only processing, so the app generates the complete configuration.
3. The first release imports the CamillaDSP export of Cavern QuickEQ only. Section 12 says what comes after it.

Still an assumption: filters keep working after the window closes.

## 12. Roadmap after the first release

**EasyCamilla is for anyone who has a ready-made correction, and wants to use it on everything they play and hear what it does.** It does not measure, generate or edit corrections. Chosen on 2027-01-01, from a short look at related projects. What users of the first release say can change the order.

| Who | What they have |
| --- | --- |
| People with room correction from any software | WAV filters, or a text file with EQ filters |
| Headphone listeners | A ready-made correction for their model |
| Laptop users | A speaker tuning that somebody made for their model |
| People who tune | Two versions of their own correction |

### Step 1: import corrections from any software
Built, see 4.1 and 4.4. Still to come: a test file from Room EQ Wizard itself.

Serves the first three groups.

- **WAV filters without a `.yml`:** one stereo file, or two mono files. The app recognises left and right from the names, and asks if it is not sure.
- **Text files with EQ filters**, in the notation of Equalizer APO, which other programs write too: peaking, shelf, high-pass and low-pass filters, preamp, delay, channel selection, `GraphicEQ` curves and convolution files.
- The app calculates the combined response of a text file and makes one FIR filter per channel. Everything after the import stays as it is: applying, loudness matching, headroom and the checks. A text file then works at every sample rate.
- What the app cannot do exactly, it names and refuses: plugins, formulas and conditions. Mixing between channels comes later, if people ask for it.
- Test files must come from the programs themselves, not only from our reading of the format.

### Step 2: a profile for each output
Needed as soon as somebody uses headphones and speakers, because a correction for one sounds wrong on the other.

- The app remembers a profile, or none, for each device, and changes along when the output changes.
- A device without a profile gets the original sound, never the profile of another device.
- The rules for volume stay: a change of output never makes the sound louder.

### Step 3: compare two corrections
- A second profile on a third path, so that A, B and bypass switch as quickly as now, all at the same loudness.
- A blind test: the app hides which one plays, the user chooses, and the app says whether the result is better than guessing.

### Not planned
Crossovers, subwoofers and active speakers, because a mistake can damage a driver. Measuring, filter editing, and microphone effects.

### Open questions
- Should the app offer a list of headphone corrections to choose from, or only import files? A list needs permission from, and updates by, its source.
- How does a laptop user find a tuning they can trust?
