"""Shared helpers for running a command under sandbox-runtime (srt).

Both ways into a sandbox use these: the interactive shell (``attach``) and
autopilot prompts (the agent adapters). Keeping the availability check and the
command prefix in one place means the two paths cannot drift apart.
"""

from __future__ import annotations

import os
import shutil
import subprocess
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


def isolated_command_prefix(sandbox: Sandbox) -> list[str]:
    """Write the sandbox's srt config and return the argv prefix that runs a
    command under it: ``prefix + ["claude", ...]``.

    Raises:
        IsolationUnavailableError: If srt cannot run on this machine.
    """
    if not srt_available():
        raise IsolationUnavailableError(
            "OS isolation is unavailable: sandbox-runtime (srt) and ripgrep (rg) "
            "must both be installed."
        )

    config_path = sandbox_config_path(sandbox)
    write_config_file(generate_srt_config(sandbox.config), config_path)
    return ["srt", "--settings", str(config_path), "--"]
