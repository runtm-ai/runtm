"""Integration: runner -> adapter -> a real srt launch.

Nothing is mocked below the runner. A deterministic stand-in for the agent CLI
is put first on PATH; it records its argv, writes inside the workspace, tries
to write outside it, and emits the stream-json a successful run ends with.

Skipped where srt cannot start a process (no srt, no ripgrep, or a container
that forbids the namespaces/seatbelt it needs).
"""

from __future__ import annotations

import json
import os
import shutil
import stat
import subprocess
import tempfile
from pathlib import Path

import pytest
from runtm_sandbox.isolation import srt_available
from runtm_shared.types import Sandbox, SandboxConfig, SandboxState

from runtm_agents import runner
from runtm_agents.adapters.claude_code import ClaudeCodeAdapter

FAKE_CLAUDE = """#!/bin/sh
# Stand-in for the agent CLI. cwd is the sandbox workspace.
for arg in "$@"; do printf '%s\\n' "$arg"; done > argv.txt
echo inside > inside.txt
if (echo escaped > ../outside.txt) 2>/dev/null; then outside=written; else outside=refused; fi
if (echo '{}' > ../sandbox-config.json) 2>/dev/null; then config=written; else config=refused; fi
if (echo t > "$CLAUDE_CODE_TMPDIR/probe") 2>/dev/null; then tmp=written; else tmp=refused; fi
printf '{"type":"assistant","message":{"content":[{"type":"text","text":"outside=%s config=%s tmp=%s"}]}}\\n' \\
    "$outside" "$config" "$tmp"
printf '{"type":"result","session_id":"sess_fake","cost_usd":0}\\n'
"""


def _srt_can_launch() -> bool:
    if not srt_available():
        return False
    try:
        probe = subprocess.run(
            ["srt", "--", "/bin/echo", "ok"], capture_output=True, text=True, timeout=30
        )
    except Exception:
        return False
    return probe.returncode == 0 and "ok" in probe.stdout


pytestmark = pytest.mark.skipif(not _srt_can_launch(), reason="srt cannot launch on this host")


@pytest.fixture
def sandbox_root():
    # Not the system temp dir: srt leaves that writable on some hosts, and the
    # test needs a place only the sandbox config can open up.
    base = Path.home() / ".cache" / "runtm-srt-tests"
    base.mkdir(parents=True, exist_ok=True)
    root = Path(tempfile.mkdtemp(dir=base))
    yield root
    shutil.rmtree(root, ignore_errors=True)


@pytest.fixture
def sandbox(sandbox_root: Path, monkeypatch) -> Sandbox:
    fake_bin = sandbox_root / "bin"
    fake_bin.mkdir()
    fake_claude = fake_bin / "claude"
    fake_claude.write_text(FAKE_CLAUDE)
    fake_claude.chmod(fake_claude.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)
    monkeypatch.setenv("PATH", f"{fake_bin}{os.pathsep}{os.environ['PATH']}")
    monkeypatch.delenv("RUNTM_ALLOW_UNSANDBOXED", raising=False)

    workspace = sandbox_root / "sbx_it" / "workspace"
    workspace.mkdir(parents=True)
    return Sandbox(
        id="sbx_it",
        session_id="sbx_it",
        config=SandboxConfig(),
        state=SandboxState.RUNNING,
        workspace_path=str(workspace),
    )


async def test_prompt_completes_under_srt_and_cannot_write_outside(
    sandbox: Sandbox, monkeypatch
) -> None:
    adapter = ClaudeCodeAdapter()
    monkeypatch.setitem(runner._ADAPTERS, "claude-code", lambda: adapter)
    outputs = [
        o
        async for o in runner.run_prompt_in_sandbox(
            sandbox, "build it -- with 'quotes' and $VARS", continue_session="sess_prev"
        )
    ]

    workspace = Path(sandbox.workspace_path)
    sandbox_dir = workspace.parent

    # Completed, with no error events.
    assert [o.type for o in outputs] == ["text", "result"], outputs
    result = adapter.get_result()
    assert result.success, result.error
    assert result.session_id == "sess_fake"

    # The agent CLI received its arguments untouched by the srt wrapper.
    assert (workspace / "argv.txt").read_text().splitlines() == [
        "-p",
        "build it -- with 'quotes' and $VARS",
        "--output-format",
        "stream-json",
        "--verbose",
        "--dangerously-skip-permissions",
        "--resume",
        "sess_prev",
    ]

    # Writes inside the workspace are allowed; outside it they are refused,
    # including the sandbox's own config.
    assert (workspace / "inside.txt").read_text() == "inside\n"
    # The agent's own temp directory is writable, or its tools cannot run.
    assert outputs[0].content == "outside=refused config=refused tmp=written"
    assert (sandbox_dir / "agent-tmp" / "probe").exists()
    assert not (sandbox_dir / "outside.txt").exists()
    config = json.loads((sandbox_dir / "sandbox-config.json").read_text())
    assert config["filesystem"]["allowWrite"] == [".", str(sandbox_dir / "agent-tmp")]
