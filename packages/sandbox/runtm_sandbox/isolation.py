"""Shared helpers for running a command under sandbox-runtime (srt).

Both ways into a sandbox use these: the interactive shell (``attach``) and
autopilot prompts (the agent adapters). Keeping the availability check and the
command prefix in one place means the two paths cannot drift apart.
"""

from __future__ import annotations

import os
import shlex
import shutil
import subprocess
from collections.abc import Callable
from pathlib import Path

import structlog
from runtm_shared.types import Sandbox

from .config import generate_srt_config, write_config_file

logger = structlog.get_logger()

# Explicit opt-out for running an agent with no OS isolation.
ALLOW_UNSANDBOXED_ENV = "RUNTM_ALLOW_UNSANDBOXED"


class IsolationUnavailableError(RuntimeError):
    """sandbox-runtime or one of its dependencies is missing."""


def srt_available() -> bool:
    """Whether srt and its dependencies can run on this machine."""
    if not shutil.which("srt"):
        return False

    # srt needs the real ripgrep binary, not Claude Code's shell alias.
    rg_path = shutil.which("rg")
    if not rg_path:
        return False

    try:
        result = subprocess.run(
            [rg_path, "--version"],
            capture_output=True,
            text=True,
            timeout=5,
        )
        if "ripgrep" in result.stdout:
            return True
    except Exception:
        pass

    return False


def unsandboxed_allowed() -> bool:
    """Whether the user explicitly opted out of OS isolation."""
    return os.environ.get(ALLOW_UNSANDBOXED_ENV, "").strip().lower() in ("1", "true", "yes")


def sandbox_config_path(sandbox: Sandbox) -> Path:
    """Where a sandbox's srt config lives: beside the workspace, outside it,
    so code running in the sandbox cannot rewrite its own restrictions."""
    return Path(sandbox.workspace_path).parent / "sandbox-config.json"


def sandbox_scratch_path(sandbox: Sandbox) -> Path:
    """A per-sandbox temp directory, beside the workspace.

    Agent CLIs keep working files (shell snapshots, sockets) in a temp
    directory. The shared system one is outside what the sandbox may write, so
    without a place of its own the agent starts but its tools fail.
    """
    return Path(sandbox.workspace_path).parent / "agent-tmp"


def isolated_command_wrapper(sandbox: Sandbox) -> Callable[[list[str]], list[str]]:
    """Write the sandbox's srt config and return a function that turns an argv
    into the argv that runs it under that config.

    The command is passed to srt as one shell-quoted string with ``-c``, which
    srt runs as given. Passing it as separate arguments is not portable: some
    srt versions join them with spaces (splitting a prompt and evaluating
    ``$`` or ``;``), others quote them again.

    Raises:
        IsolationUnavailableError: If srt cannot run on this machine.
    """
    if not srt_available():
        raise IsolationUnavailableError(
            "OS isolation is unavailable: sandbox-runtime (srt) and ripgrep (rg) "
            "must both be installed."
        )

    scratch = sandbox_scratch_path(sandbox)
    scratch.mkdir(parents=True, exist_ok=True)

    srt_config = generate_srt_config(sandbox.config)
    srt_config["filesystem"]["allowWrite"].append(str(scratch))
    config_path = sandbox_config_path(sandbox)
    write_config_file(srt_config, config_path)

    srt_argv = ["srt", "--settings", str(config_path), "-c"]
    # CLAUDE_CODE_TMPDIR is what Claude Code reads; TMPDIR covers the rest.
    env_argv = ["env", f"TMPDIR={scratch}", f"CLAUDE_CODE_TMPDIR={scratch}"]

    def wrap(argv: list[str]) -> list[str]:
        return [*srt_argv, shlex.join([*env_argv, *argv])]

    return wrap
