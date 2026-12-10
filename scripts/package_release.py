"""Build and smoke-test portable release artifacts on the native target OS."""

import argparse
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parent.parent


def go_env(name):
    return subprocess.check_output(["go", "env", name], text=True).strip()


def archive(output, paths, zip_format):
    if zip_format:
        with zipfile.ZipFile(output, "w", zipfile.ZIP_DEFLATED) as bundle:
            for source, name in paths:
                if source.is_dir():
                    for file in sorted(source.rglob("*")):
                        if file.is_file():
                            bundle.write(file, str(Path(name) / file.relative_to(source)))
                else:
                    bundle.write(source, name)
    else:
        with tarfile.open(output, "w:gz") as bundle:
            for source, name in paths:
                bundle.add(source, arcname=name)


def build(name, options, cgo):
    env = os.environ.copy()
    env["CGO_ENABLED"] = "1" if cgo else "0"
    subprocess.run(["go", "build", "-trimpath", *options, "-o", str(name), "."],
                   cwd=ROOT, env=env, check=True)


def desktop_bundle(directory, platform, version):
    extension = ".exe" if platform == "windows" else ""
    binary = directory / ("suda-desktop" + extension)
    flags = f"-s -w -X main.releaseVersion={version}" + (" -H=windowsgui" if extension else "")
    build(binary, ["-tags", "desktop", "-ldflags", flags], cgo=True)
    subprocess.run([str(binary), "--self-test"], check=True, timeout=30)
    if platform != "darwin":
        return binary

    bundle = directory / "SUDA SD AI Proxy.app"
    macos = bundle / "Contents" / "MacOS"
    macos.mkdir(parents=True)
    shutil.move(binary, macos / binary.name)
    with (bundle / "Contents" / "Info.plist").open("wb") as output:
        plistlib.dump({
            "CFBundleDevelopmentRegion": "zh_CN",
            "CFBundleExecutable": binary.name,
            "CFBundleIdentifier": "cn.edu.suda.sdai-proxy",
            "CFBundleInfoDictionaryVersion": "6.0",
            "CFBundleName": "SUDA SD AI Proxy",
            "CFBundlePackageType": "APPL",
            "CFBundleShortVersionString": version.lstrip("v"),
            "CFBundleVersion": version.lstrip("v"),
            "NSHighResolutionCapable": True,
        }, output)
    subprocess.run(["codesign", "--force", "--sign", "-", str(bundle)], check=True)
    subprocess.run(["codesign", "--verify", "--deep", "--strict", str(bundle)], check=True)
    return bundle


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    if not re.fullmatch(r"v\d+\.\d+\.\d+", args.version):
        parser.error("--version must be a Git tag such as v1.0.0")
    args.out.mkdir(parents=True, exist_ok=True)
    platform, arch = go_env("GOOS"), go_env("GOARCH")
    if platform not in ("linux", "windows", "darwin"):
        parser.error("this platform is not supported")
    zipped = platform != "linux"
    suffix = f"{args.version}-{platform}-{arch}" + (".zip" if zipped else ".tar.gz")
    with tempfile.TemporaryDirectory(prefix="suda-release-") as temp:
        directory = Path(temp).resolve()
        desktop = desktop_bundle(directory, platform, args.version)
        proxy = directory / ("suda-proxy.exe" if platform == "windows" else "suda-proxy")
        build(proxy, ["-ldflags", f"-s -w -X main.releaseVersion={args.version}"], cgo=False)
        compiled_version = subprocess.check_output([str(proxy), "-version"], timeout=10, text=True).strip()
        if compiled_version != args.version:
            raise SystemExit("standalone executable has the wrong release version")
        readme = (ROOT / "README.md", "README.md")
        license_file = (ROOT / "desktop-assets" / "OFL.txt", "FONT-LICENSE.txt")
        archive(args.out / ("suda-desktop-" + suffix),
                [(desktop, desktop.name), readme, license_file], zipped)
        archive(args.out / ("suda-proxy-" + suffix), [(proxy, proxy.name), readme], zipped)


if __name__ == "__main__":
    main()
