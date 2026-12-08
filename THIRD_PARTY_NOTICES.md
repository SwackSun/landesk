# Third-party notices

The Windows installer includes a modified AGPLv3 RustDesk host, Sciter from SDK revision f33df075d9eb2f8d252cb88f1b2c8096e56197ed, and the LANDesk frontend. The installer includes the pinned Sciter EULA, Rust build inventory, native library notices, Tokio 1.44.2 MIT text and the separate xxhash MIT text. See [host build inputs and changes](app/landesk-service/BUILD.md).

| Component | Use and licensing |
| --- | --- |
| LANDesk | The controller, desktop application, and integration scripts use the [project MIT license](LICENSE). |
| CardputerZero player | The sources under app/rustdesk-cpz/src retain the [CZLite contributors' MIT license](app/rustdesk-cpz/LICENSE). |
| libvpx 1.16.0 | The pinned source archive in app/rustdesk-cpz/dependencies includes the WebM Project's BSD license and patent grant. Both packages install LICENSE and PATENTS. [Upstream](https://chromium.googlesource.com/webm/libvpx/+/refs/tags/v1.16.0/) |
| Go and Go modules | go.mod and go.sum pin the application dependencies. The packages carry the applicable notices for the Go runtime, protobuf, Go x modules and the pairing libraries, including go-srp, go-crypto, bcrypt, CIRCL, saferith and pkg/errors. Ubuntu also installs the klauspost/compress license and Caleb Spare's separate MIT notice for its embedded xxhash implementation. [License texts](licenses/) |
| Zero runtime | zero-runtime-1.0.17.ar contains retained files from the project's previously distributed landesk-cpz 1.0.17 package. These include cpz-desktop, cpz-keypad and the legacy rustdesk-cpz-play binary, startup and package scripts, symlinks and original notices. The controller and 1080p helpers are built from the current sources. The archive is a build input. Its SHA-256 is checked by the packaging script. |
| GNU C Library | The Zero native helpers use the firmware's shared GNU C Library. The IPK includes a notice and the LGPL 2.1 text. [GNU C Library](https://sourceware.org/glibc/) |
| RustDesk | Ubuntu uses the independently installed RustDesk application as its local desktop backend. The Go wire implementation describes the RustDesk protocol. The unmodified upstream source is included under upstream/rustdesk with its pinned hbb_common tree expanded. Upstream RustDesk is licensed under the GNU Affero General Public License, version 3. [Pinned upstream license](https://github.com/rustdesk/rustdesk/blob/95cca3f661f635b3cc85c04935fe8d96d8f432ef/LICENCE) |
| FFmpeg, Python/Tk | These are Ubuntu system dependencies. The DEB installs the LANDesk interface and declares its external dependencies in the control file. |
