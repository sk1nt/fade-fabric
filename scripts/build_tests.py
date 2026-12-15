#!/usr/bin/env python3
"""Explicit upstream collective-test setup; never invoked by probe or bench."""

from __future__ import annotations

import argparse
import os
import re
import shlex
import subprocess
import sys
from pathlib import Path

UPSTREAMS = {
    "nccl": "https://github.com/NVIDIA/nccl-tests.git",
    "rccl": "https://github.com/ROCm/rccl-tests.git",
}


def _path(value: str) -> Path:
    path = Path(value).expanduser().absolute()
    # Upstream recipes interpolate paths into shell commands without quoting.
    if not re.fullmatch(r"[A-Za-z0-9_./+\-]+", str(path)):
        raise argparse.ArgumentTypeError("paths must contain only letters, digits, _./+-")
    return path


def _positive(value: str) -> int:
    number = int(value)
    if number < 1:
        raise argparse.ArgumentTypeError("must be positive")
    return number


def _run(argv: list[str], *, cwd: Path | None = None, capture: bool = True) -> str:
    print(f"+ {shlex.join(argv)}", flush=True)
    env = os.environ.copy()
    # Ambient make control flags can change the makefile, target or output directory.
    for key in ("MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "GNUMAKEFLAGS", "MAKEFILES"):
        env.pop(key, None)
    result = subprocess.run(argv, cwd=cwd, env=env, check=True, text=True, capture_output=capture)
    return (result.stdout or "").strip()


def _check_source(source: Path, upstream: str, revision: str) -> None:
    if source.is_symlink() or source.resolve() != source or not (source / ".git").is_dir():
        raise ValueError("source must be a standalone checkout, not a symlink/worktree")
    if (source / ".git").is_symlink():
        raise ValueError("refusing symlinked .git")

    def git(*args: str) -> str:
        return _run(["git", *args], cwd=source)

    if Path(git("rev-parse", "--show-toplevel")) != source:
        raise ValueError("unexpected source root")
    if git("remote", "get-url", "--all", "origin") != upstream:
        raise ValueError("unexpected origin; refusing to change it")
    if git("rev-parse", "HEAD") != revision:
        raise ValueError("unexpected HEAD; use a new source directory for another revision")
    if git("status", "--porcelain=v1", "--untracked-files=all"):
        raise ValueError("dirty source (tracked or untracked files); refusing to overwrite")
    # Ignored build output is expected; ignored source/configuration is not.
    if git(
        "status",
        "--porcelain=v1",
        "--ignored",
        "--untracked-files=all",
        "--",
        ".",
        ":(exclude)build",
    ):
        raise ValueError("unexpected ignored files outside build/")
    output = source / "build"
    if output.is_symlink() or (output.exists() and not output.is_dir()):
        raise ValueError("build/ must be a directory, not a file or symlink")
    if output.exists() and any(path.is_symlink() for path in output.rglob("*")):
        raise ValueError("refusing symlinks inside build/")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("backend", choices=UPSTREAMS)
    parser.add_argument(
        "--revision", required=True, help="full upstream 40-hex commit SHA; no default"
    )
    parser.add_argument(
        "--fetch", action="store_true", help="allow network to create a missing checkout"
    )
    parser.add_argument("--source-dir", type=_path, help="default: third_party/<backend>-tests")
    parser.add_argument("--cuda-home", type=_path)
    parser.add_argument("--nccl-home", type=_path)
    parser.add_argument(
        "--cuda-archs", help="space/comma-separated architectures; default: CUDA_ARCHS env"
    )
    parser.add_argument("--rocm-path", type=_path)
    parser.add_argument("--rccl-home", type=_path)
    parser.add_argument("--gpu-targets", help="space/comma-separated gfx targets (RCCL)")
    parser.add_argument("--mpi", choices=("0", "1"), default="0")
    parser.add_argument("--mpi-home", type=_path)
    parser.add_argument("--jobs", type=_positive, default=1)
    args = parser.parse_args(argv)
    if not re.fullmatch(r"[0-9a-fA-F]{40}", args.revision):
        parser.error("--revision must be a full 40-hex commit SHA, not a branch/tag")
    revision = args.revision.lower()
    if (args.mpi == "1") != (args.mpi_home is not None):
        parser.error("--mpi 1 requires --mpi-home; --mpi-home requires --mpi 1")

    variables = [f"MPI={args.mpi}"]
    if args.mpi_home:
        variables.append(f"MPI_HOME={args.mpi_home}")
    if args.backend == "nccl":
        if args.rocm_path or args.rccl_home or args.gpu_targets:
            parser.error("ROCm/RCCL options require backend rccl")
        archs = re.split(r"[ ,]+", args.cuda_archs or os.environ.get("CUDA_ARCHS", ""))
        if not archs or any(not re.fullmatch(r"[0-9]{2,3}[a-z]?", arch) for arch in archs):
            parser.error("set --cuda-archs or CUDA_ARCHS explicitly (e.g. 120 for sm_120)")
        gencode = " ".join(f"-gencode=arch=compute_{arch},code=sm_{arch}" for arch in archs)
        variables += [
            f"CUDA_HOME={args.cuda_home or '/usr/local/cuda'}",
            f"NCCL_HOME={args.nccl_home or '/usr'}",
            f"CUDA_ARCHS={' '.join(archs)}",
            f"NVCC_GENCODE={gencode}",
        ]
    else:
        if args.cuda_home or args.nccl_home or args.cuda_archs:
            parser.error("CUDA/NCCL options require backend nccl")
        targets = re.split(r"[ ,]+", args.gpu_targets or "")
        if not targets or any(not re.fullmatch(r"gfx[0-9a-f]+", target) for target in targets):
            parser.error("--gpu-targets is required (e.g. gfx942)")
        rocm = args.rocm_path or Path("/opt/rocm")
        variables += [
            f"ROCM_PATH={rocm}",
            f"HIP_HOME={rocm}",
            f"NCCL_HOME={args.rccl_home or rocm}",
            f"GPU_TARGETS={' '.join(targets)}",
        ]
    source = args.source_dir or _path(f"third_party/{args.backend}-tests")
    upstream = UPSTREAMS[args.backend]
    try:
        if not source.exists() and not source.is_symlink():
            if not args.fetch:
                raise ValueError("source missing; pass --fetch to opt into upstream network access")
            if source.resolve() != source:
                raise ValueError("refusing symlinked source parent")
            source.mkdir(parents=True, exist_ok=False)
            _run(["git", "init", str(source)])
            _run(["git", "remote", "add", "origin", upstream], cwd=source)
            _run(["git", "fetch", "--depth=1", "origin", revision], cwd=source)
            fetched = _run(["git", "rev-parse", "FETCH_HEAD^{commit}"], cwd=source)
            if fetched != revision:
                raise ValueError("fetched commit does not match requested revision")
            _run(["git", "checkout", "--detach", revision], cwd=source)
        _check_source(source, upstream, revision)
        # Force recompilation: make does not track architecture/MPI flag changes.
        _run(
            [
                "make",
                "-B",
                f"-j{args.jobs}",
                "-C",
                str(source),
                "all",
                f"BUILDDIR={source / 'build'}",
                *variables,
            ],
            capture=False,
        )
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        print(f"setup failed: {exc}", file=sys.stderr)
        if isinstance(exc, subprocess.CalledProcessError) and exc.stderr:
            print(exc.stderr, file=sys.stderr)
        return 3
    variable = f"FABRIC_{args.backend.upper()}_TESTS_DIR"
    print(f"Built {args.backend}-tests at {revision}. No benchmarks executed.")
    print(f"export {variable}={shlex.quote(str(source / 'build'))}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
