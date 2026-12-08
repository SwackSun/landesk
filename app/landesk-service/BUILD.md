# Building LANDesk for Windows x64

Use the source archive for the tag shown in **More → About LANDesk**. The archive includes the original RustDesk and hbb_common snapshots, the LANDesk changes in `backend.patch`, desktop resources, and the installer. See [upstream revisions](../../upstream/README.md).

On 2026-12-08 the Windows candidate integration was built with the existing LANDesk patch. It changes the host identity and artwork, integrates local service and IPC handling, and adapts desktop sharing and input. The patch applies in a separate build directory.

1. In Linux or WSL install Bash, Git, Python 3, Go 1.23 or later, MinGW-w64, pkg-config, Make and NASM. From the checkout root run `bash script/build-landesk-windows`.
2. On Windows use an x64 Visual Studio 2022 C++ developer shell, Windows SDK, Python 3.11 or later, Git, Rustup with `1.75.0-x86_64-pc-windows-msvc`, libclang and WiX 4.0.6. Set `VCPKG_ROOT` to vcpkg revision `9e593bb18ea69cc5095e012465dcd675a822ed0d` and `LIBCLANG_PATH` to the directory containing libclang.dll.
3. From the checkout root install the native libraries and build the MSI.

```powershell
& "$env:VCPKG_ROOT/vcpkg.exe" install --classic --triplet x64-windows-static "--overlay-ports=$PWD/upstream/rustdesk/res/vcpkg" libvpx aom libyuv opus libjpeg-turbo
python script/build-landesk-service.py --frontends-built
```

The script checks the frontend PE version against `app/landesk/internal/release/VERSION`, builds the host using the pinned Cargo.lock with the inline feature, verifies the Sciter DLL and EULA by SHA-256 and writes the tagged MSI in `app/out/landesk/`. Use `--stage-only` to reproduce the patched source without compiling.

The Windows product version is `major.minor.(patch × 100 + slot)`. Slots 1–98 identify the numbered candidates and slot 99 identifies the final release. Major and minor range from 0 to 255, patch from 0 to 654. Use the three-field value for the store and the full tag for GitHub. The host executable retains the upstream RustDesk engine version.

For a public build, compile the native vcpkg libraries under a neutral build path with binary caching disabled. Rust path remapping does not change strings already embedded in static C/C++ libraries. Set Rust's `--remap-path-prefix` for the checkout and user profile, and pass the MSVC linker option `/PDBALTPATH:%_PDB%`. Inspect the extracted MSI payload before uploading the release.
