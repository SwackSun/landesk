LANDesk 1.1.9 for Windows x64, Ubuntu 26.04 amd64 (X11), and CardputerZero aarch64.

- Windows includes the LANDesk frontend, modified RustDesk host, and Sciter runtime. The app displays v1.1.9. Windows Installer and CPZ AppStore use the sortable package version 1.1.999. The existing UpgradeCode is retained.
- The Zero controller supports its built-in LCD and external HDMI. Compatible boards and displays can negotiate H.264 for 1080p output from Windows.
- Use the DEB for Ubuntu, IPK for CardputerZero, or MSI for Windows. Verify downloaded files against SHA256SUMS. The source archive contains the build scripts, pinned RustDesk and hbb_common snapshots, Windows host patch, and third-party notices.

Thanks to RustDesk and its contributors. Sciter is distributed under its own license.
