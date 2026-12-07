#!/usr/bin/env python3
"""Build immutable binary archives, checksums, and a Homebrew formula (stdlib only)."""
import argparse
import gzip
import hashlib
import io
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
TARGETS = ("darwin/arm64", "darwin/amd64", "linux/arm64", "linux/amd64")


def archive(destination, binary):
    """Use fixed metadata so the archive checksum is reproducible."""
    with destination.open("wb") as raw:
        with gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as zipped:
            with tarfile.open(fileobj=zipped, mode="w") as tar:
                entries = [(binary, "tessera"), (ROOT / "README.md", "README.md")]
                entries += [(p, p.relative_to(ROOT).as_posix()) for p in sorted((ROOT / "skills" / "tessera").rglob("*")) if p.is_file()]
                for path, name in entries:
                    data = path.read_bytes()
                    info = tarfile.TarInfo(name)
                    info.size = len(data)
                    info.mode = 0o755 if name == "tessera" else 0o644
                    tar.addfile(info, io.BytesIO(data))


def formula(version, sums):
    base = f"https://github.com/tesserahq/tessera-cli/releases/download/v{version}"
    sections = []
    for platform, brew_os in (("darwin", "macos"), ("linux", "linux")):
        sections.append(f'''  on_{brew_os} do
    if Hardware::CPU.arm?
      url "{base}/tessera_{version}_{platform}_arm64.tar.gz"
      sha256 "{sums[f'{platform}/arm64']}"
    else
      url "{base}/tessera_{version}_{platform}_amd64.tar.gz"
      sha256 "{sums[f'{platform}/amd64']}"
    end
  end''')
    return f'''class Tessera < Formula
  desc "Command-line access to Tessera services for humans and agents"
  homepage "https://github.com/tesserahq/tessera-cli"
  version "{version}"

{chr(10).join(sections)}

  def install
    bin.install "tessera"
    pkgshare.install "skills"
    doc.install "README.md"
  end

  def caveats
    <<~EOS
      Install or refresh the bundled agent skill after each upgrade:
        tessera skills install --target claude
        tessera skills install --target codex
      Check what is installed with: tessera skills status
    EOS
  end

  test do
    version = JSON.parse(shell_output("#{{bin}}/tessera version --agent"))
    assert version.fetch("ok")
    assert_equal self.version.to_s, version.fetch("data").fetch("version")
    help = JSON.parse(shell_output("#{{bin}}/tessera custos roles list --help --agent"))
    assert_equal "global", help.fetch("data").fetch("scope")
  end
end
'''


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True, help="SemVer without the leading v")
    parser.add_argument("--output", type=Path, default=ROOT / "dist")
    parser.add_argument("--target", action="append", choices=TARGETS, help="Limit platforms for a native CI smoke test; default builds all four")
    args = parser.parse_args()
    if not re.fullmatch(r"(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)(?:-[0-9A-Za-z]+(?:[.-][0-9A-Za-z]+)*)?", args.version):
        parser.error("--version must be a SemVer release or prerelease, without a leading v")
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    if any(output.iterdir()):
        parser.error("--output must be empty; do not mix artifacts from different builds")
    targets = args.target or TARGETS
    sums, manifest = {}, []
    with tempfile.TemporaryDirectory(prefix="tessera-release-") as temp:
        for target in targets:
            platform, arch = target.split("/")
            binary = Path(temp) / f"tessera-{platform}-{arch}"
            env = dict(os.environ, GOOS=platform, GOARCH=arch, CGO_ENABLED="0")
            subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-ldflags", f"-s -w -X main.version={args.version}", "-o", str(binary), "./cmd/tessera"], cwd=ROOT, env=env, check=True)
            name = f"tessera_{args.version}_{platform}_{arch}.tar.gz"
            destination = output / name
            archive(destination, binary)
            digest = hashlib.sha256(destination.read_bytes()).hexdigest()
            sums[target] = digest
            manifest.append(f"{digest}  {name}\n")
            print(f"Built {name}", flush=True)
    (output / "SHA256SUMS").write_text("".join(sorted(manifest)))
    if set(sums) == set(TARGETS):
        (output / "tessera.rb").write_text(formula(args.version, sums))


if __name__ == "__main__":
    main()
