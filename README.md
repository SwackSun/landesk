# LANDesk

LANDesk shares a desktop between Windows x64, Ubuntu on X11 and CardputerZero over a private network. Pair the devices with the code shown on the host. Release v1.1.9 includes the Windows x64 MSI, Ubuntu amd64 DEB and Zero aarch64 IPK.

[Download the release](https://github.com/SwackSun/landesk/releases) · [Installation and pairing guide](app/landesk/USAGE.zh-CN.md)

## Build Windows x64

The Windows MSI includes a modified RustDesk host and the Sciter runtime. The corresponding source and installer are in this tree. [Build Windows](app/landesk-service/BUILD.md)

## Build Ubuntu

Use Ubuntu amd64 with Go, GCC, GNU Make, binutils, NASM or Yasm, pkg-config, and dpkg-dev. Build from the repository root. The release was tested on Ubuntu 26.04 with Go 1.26.11. Install RustDesk 1.5.3 or later, Tk, and FFmpeg to run the desktop application.

```sh
bash script/build-landesk-linux
```

## Build CardputerZero

Use Go, Bash, GNU Make, tar, gzip, binutils, the LGPL 2.1 license text, and an AArch64 GNU SDK matching the target firmware. Put the SDK tools on PATH and set ZERO_CC to the SDK compiler. Set DRM_INCLUDE_DIR when the SDK's DRM headers are in another location. The 1.1.8 display and playback helpers use the target's shared glibc. The tested firmware provides glibc 2.44.

```sh
export PATH="$SDK/host/bin:$PATH"
export ZERO_CC="$SDK/host/bin/aarch64-buildroot-linux-gnu-gcc"
bash script/build-landesk-zero --package
```

Both scripts write packages under `app/out/landesk/`. The Zero build recompiles the controller, display manager, and VP8 playback helper. Three previously distributed native helpers and the init script come from the bundled, checksum-verified 1.0.17 runtime archive. This keeps the build independent of the store's changing download URLs. See the component inventory for details.

## RustDesk source

This repository vendors the unmodified [RustDesk 1.5.3 and hbb_common snapshots](upstream/README.md) as ordinary files. RustDesk is licensed under AGPL v3. LANDesk's MIT license applies to its original code. The Ubuntu package uses an independently installed RustDesk. The Zero package includes no RustDesk Windows service.

## License

Original LANDesk code is licensed under the MIT License. Third-party components retain their respective licenses. [License](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md)

We thank the [RustDesk project](https://github.com/rustdesk/rustdesk) and its contributors for making their remote desktop software open source.
