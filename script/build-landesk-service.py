"""Build the Windows LAN Desk service backend and package the Windows application."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import tomllib
import urllib.request
from windows_version import VERSION, package_version


ROOT = Path(__file__).resolve().parents[1]
UPSTREAM = ROOT / "upstream/rustdesk"
PACKAGE = ROOT / "app/landesk-service"
BUILD = ROOT / "app/build"
OUT = ROOT / "app/out/landesk"
FRONTEND = BUILD / "landesk/windows-package"
SCITER = "https://raw.githubusercontent.com/c-smile/sciter-sdk/f33df075d9eb2f8d252cb88f1b2c8096e56197ed/"


def stage():
    patch = PACKAGE / "backend.patch"
    icon = (ROOT / "app/landesk/cmd/landesk/landesk.ico").read_bytes()
    window_icon = (PACKAGE / "landesk-128.png").read_bytes()
    digest = hashlib.sha256()
    for path in sorted(UPSTREAM.rglob("*")):
        if path.is_file():
            digest.update(path.relative_to(UPSTREAM).as_posix().encode() + b"\0")
            digest.update(hashlib.sha256(path.read_bytes()).digest())
    digest.update(patch.read_bytes() + icon + window_icon)
    source = BUILD / ("landesk-host-" + digest.hexdigest()[:12])
    if source.is_dir():
        return source
    BUILD.mkdir(exist_ok=True, parents=True)
    with tempfile.TemporaryDirectory(dir=BUILD) as work:
        work = Path(work)
        tree = work / "src"
        shutil.copytree(UPSTREAM, tree)
        env = dict(os.environ, GIT_CEILING_DIRECTORIES=str(work))
        subprocess.run(["git", "apply", "--no-index", patch], cwd=tree, env=env, check=True)
        for filename in ("icon.ico", "tray-icon.ico"):
            (tree / "res" / filename).write_bytes(icon)
        (tree / "res/landesk-icon.uri").write_bytes(b"data:image/png;base64," + base64.b64encode(window_icon))
        subprocess.run([sys.executable, "-X", "utf8", "res/inline-sciter.py"], cwd=tree, check=True)
        tree.rename(source)
    return source


def runtime_file(dest, url, digest):
    if not dest.exists() or hashlib.sha256(dest.read_bytes()).hexdigest() != digest:
        with urllib.request.urlopen(SCITER + url, timeout=90) as response:
            data = response.read()
        if hashlib.sha256(data).hexdigest() != digest:
            raise ValueError(f"Sciter checksum mismatch for {url}")
        dest.write_bytes(data)


def build_backend(source, env, payload):
    # Cargo reports fresh artifacts too, so incremental and clean builds use the same inventory.
    command = ["cargo", "+1.75.0", "build", "--locked", "--release", "--features", "inline",
               "--bin", "rustdesk", "--message-format=json-render-diagnostics"]
    build = subprocess.run(command, cwd=source, env=env, stdout=subprocess.PIPE, check=True)
    crates = {}
    for line in build.stdout.splitlines():
        message = json.loads(line)
        if message["reason"] == "compiler-artifact":
            crate = Path(message["manifest_path"]).parent
            name, version = message["package_id"].split()[:2]
            crates[name, version] = crate

    with (payload / "Rust-libraries.txt").open("w", encoding="utf-8", newline="\n") as notices:
        notices.write("RustDesk host build inventory (includes build-time dependencies)\n")
        for (name, version), crate in sorted(crates.items()):
            package = tomllib.loads((crate / "Cargo.toml").read_text(encoding="utf-8"))["package"]
            notices.write(f"\n=== {name} {version} ===\n")
            for key in ("license", "repository"):
                if isinstance(package.get(key), str):
                    notices.write(f"{key}: {package[key]}\n")
            folder = crate
            boundary = next((p for p in (crate, *crate.parents) if p == source or
                             (p / ".cargo-ok").is_file() or (p / ".git").exists()), crate)
            files = set()
            if isinstance(package.get("license-file"), str):
                files.add(crate / package["license-file"])
            while True:
                for path in folder.iterdir():
                    if path.name.upper().startswith(("LICENSE", "LICENCE", "COPYING", "NOTICE", "PATENTS")):
                        if path.is_file():
                            files.add(path)
                        elif path.is_dir():
                            files.update(p for p in path.rglob("*") if p.is_file())
                if files or folder == boundary:
                    break
                folder = folder.parent
            for path in sorted(files):
                notices.write(path.name + "\n" + path.read_text(encoding="utf-8-sig", errors="replace") + "\n")
            if not files:
                notices.write("See the pinned package source in Cargo.lock for its licensing terms.\n")
    # The pinned Tokio crate carries its MIT notice at the crate root.
    shutil.copyfile(crates["tokio", "1.44.2"] / "LICENSE", payload / "Tokio-LICENSE.txt")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--stage-only", action="store_true")
    parser.add_argument("--frontends-built", action="store_true",
                        help="Use the output of script/build-landesk-windows from this checkout")
    args = parser.parse_args()
    source = stage()
    if args.stage_only:
        print(source)
        return
    if sys.platform != "win32":
        parser.error("Run on x64 Windows in the Visual Studio x64 developer shell")
    if not args.frontends_built:
        subprocess.run(["wsl.exe", "--exec", "bash", "script/build-landesk-windows"],
                       cwd=ROOT, check=True)
    if not (FRONTEND / "landesk.exe").is_file():
        parser.error("Build the Windows frontend first")
    OUT.mkdir(parents=True, exist_ok=True)
    target = BUILD / "rustdesk-target"
    env = dict(os.environ, CARGO_TARGET_DIR=str(target))
    if "INCLUDE" in env and "BINDGEN_EXTRA_CLANG_ARGS" not in env:
        includes = [path.rstrip("/\\") for path in env["INCLUDE"].split(";") if path]
        env["BINDGEN_EXTRA_CLANG_ARGS"] = " ".join(f'-isystem "{path}"' for path in includes)
    payload = BUILD / "landesk-msi"
    payload.mkdir(exist_ok=True)
    tag = VERSION.read_text(encoding="utf-8").strip()
    version = package_version(tag)
    info = subprocess.check_output(
        ["powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
         "$v=(Get-Item -LiteralPath $env:LANDESK_PE).VersionInfo; $v.FileVersion; $v.ProductVersion; "
         "'{0}.{1}.{2}.{3}' -f $v.FileMajorPart,$v.FileMinorPart,$v.FileBuildPart,$v.FilePrivatePart"],
        env=dict(env, LANDESK_PE=str(FRONTEND / "landesk.exe")), text=True).splitlines()
    if info != [version, tag, version + ".0"]:
        parser.error(f"Frontend PE version {info!r} does not match {tag} ({version})")
    build_backend(source, env, payload)
    shutil.copyfile(target / "release/rustdesk.exe", payload / "LANDeskHost.exe")
    runtime_file(payload / "sciter.dll", "bin.win/x64/sciter.dll",
                 "4d97528e157c55ef1fabe9e37a9697116ab66660d7da6163f90a3a7abf80dd56")
    runtime_file(payload / "sciter-license.htm", "license.htm",
                 "a52733cc90fb112a730b67bbbe6fc1102fad644753af9bd584cab8ba0da3db49")
    libraries = Path(env["VCPKG_ROOT"]) / "installed/x64-windows-static/share"
    with (payload / "Native-libraries.txt").open("w", encoding="utf-8", newline="\n") as notices:
        for lib in ["aom", "libjpeg-turbo", "libvpx", "libyuv", "opus"]:
            manifests = list((libraries.parent.parent / "vcpkg/info").glob(f"{lib}_*_x64-windows-static.list"))
            if len(manifests) != 1:
                raise ValueError(f"Expected one installed x64-windows-static manifest for {lib}")
            notices.write(manifests[0].stem + "\n")
            notices.write((libraries / lib / "copyright").read_text(encoding="utf-8") + "\n\n")
    extension_cache = BUILD / "wix-extensions"
    extension_cache.mkdir(exist_ok=True)
    ui = "WixToolset.UI.wixext/4.0.6"
    if not (extension_cache / ".wix/extensions" / ui / "wixext4/WixToolset.UI.wixext.dll").is_file():
        subprocess.run(["wix", "extension", "add", ui], cwd=extension_cache, check=True)
    subprocess.run(["wix", "build", "-arch", "x64", "-ext", ui, "-culture", "zh-CN", "-d", f"Payload={payload}",
                    "-d", f"PackageVersion={version}", "-d", f"Root={ROOT}", "-d", f"Frontend={FRONTEND}", "-intermediatefolder", payload / "obj",
                    "-pdbtype", "none", "-o", payload / "landesk-windows-x64.msi",
                    PACKAGE / "installer.wxs"], cwd=extension_cache, check=True)
    candidate = OUT / f"landesk-{tag}-windows-x64.msi"
    (payload / "landesk-windows-x64.msi").replace(candidate)
    shutil.copyfile(candidate, OUT / "landesk-windows-x64.msi")
    print(f"{tag}  MSI {version}  {hashlib.sha256(candidate.read_bytes()).hexdigest()}  {candidate}")


if __name__ == "__main__":
    main()
