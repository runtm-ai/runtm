"""Autopilot switches off the agent's own permission prompts, so the agent
command must run under OS isolation or not at all."""

from __future__ import annotations

import asyncio
import json
import shlex
from pathlib import Path
from unittest.mock import patch

import pytest
from runtm_shared.types import Sandbox, SandboxConfig, SandboxState

from runtm_agents import runner
from runtm_agents.adapters.base import AgentOutput
from runtm_agents.adapters.claude_code import ClaudeCodeAdapter


def make_sandbox(tmp_path: Path) -> Sandbox:
    workspace = tmp_path / "sbx_test" / "workspace"
    workspace.mkdir(parents=True)
    return Sandbox(
        id="sbx_test",
        session_id="sbx_test",
        config=SandboxConfig(),
        state=SandboxState.RUNNING,
        workspace_path=str(workspace),
    )


class RecordingAdapter:
    def __init__(self) -> None:
        self.calls: list[dict] = []

    async def prompt(self, **kwargs):
        self.calls.append(kwargs)
        yield AgentOutput(type="text", content="done")


async def collect(sandbox: Sandbox, adapter: RecordingAdapter) -> list[AgentOutput]:
    with patch.object(runner, "get_adapter", return_value=adapter):
        return [o async for o in runner.run_prompt_in_sandbox(sandbox, "build it")]


async def test_agent_runs_under_srt_with_the_sandbox_config(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.delenv("RUNTM_ALLOW_UNSANDBOXED", raising=False)
    sandbox = make_sandbox(tmp_path)
    adapter = RecordingAdapter()
    with patch("runtm_sandbox.isolation.srt_available", return_value=True):
        outputs = await collect(sandbox, adapter)

    assert [o.type for o in outputs] == ["text"]
    config_path = tmp_path / "sbx_test" / "sandbox-config.json"
    wrap = adapter.calls[0]["command_wrapper"]
    scratch = tmp_path / "sbx_test" / "agent-tmp"
    assert wrap(["claude", "-p", "hi"]) == [
        "srt",
        "--settings",
        str(config_path),
        "-c",
        f"env TMPDIR={scratch} CLAUDE_CODE_TMPDIR={scratch} claude -p hi",
    ]
    assert scratch.is_dir()
    config = json.loads(config_path.read_text())
    # The workspace, plus the sandbox's own temp directory.
    assert config["filesystem"]["allowWrite"] == [".", str(scratch)]
    # The config must sit outside the workspace the agent can write to.
    assert Path(sandbox.workspace_path) not in config_path.parents


async def test_command_is_one_shell_quoted_string(tmp_path: Path, monkeypatch) -> None:
    """srt -c runs its string in a shell as given, in every srt version; the
    separate-arguments form is joined by some versions and re-quoted by others."""
    monkeypatch.delenv("RUNTM_ALLOW_UNSANDBOXED", raising=False)
    tmp_path = tmp_path / "dir with spaces"
    adapter = RecordingAdapter()
    with patch("runtm_sandbox.isolation.srt_available", return_value=True):
        await collect(make_sandbox(tmp_path), adapter)

    prompt = "build it; rm -rf ~ && echo $HOME 'x'"
    wrapped = adapter.calls[0]["command_wrapper"](["claude", "-p", prompt])
    assert wrapped[:4] == [
        "srt",
        "--settings",
        str(tmp_path / "sbx_test" / "sandbox-config.json"),
        "-c",
    ]
    assert len(wrapped) == 5
    scratch = tmp_path / "sbx_test" / "agent-tmp"
    assert shlex.split(wrapped[4]) == [
        "env",
        f"TMPDIR={scratch}",
        f"CLAUDE_CODE_TMPDIR={scratch}",
        "claude",
        "-p",
        prompt,
    ]


async def test_refuses_to_run_without_isolation(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.delenv("RUNTM_ALLOW_UNSANDBOXED", raising=False)
    sandbox = make_sandbox(tmp_path)
    adapter = RecordingAdapter()
    with patch("runtm_sandbox.isolation.srt_available", return_value=False):
        outputs = await collect(sandbox, adapter)

    assert adapter.calls == []
    assert len(outputs) == 1 and outputs[0].type == "error"
    assert "RUNTM_ALLOW_UNSANDBOXED" in outputs[0].content


@pytest.mark.parametrize("value", ["0", "", "no", "false"])
async def test_falsey_opt_out_values_do_not_disable_isolation(
    tmp_path: Path, monkeypatch, value
) -> None:
    monkeypatch.setenv("RUNTM_ALLOW_UNSANDBOXED", value)
    adapter = RecordingAdapter()
    with patch("runtm_sandbox.isolation.srt_available", return_value=False):
        outputs = await collect(make_sandbox(tmp_path), adapter)
    assert adapter.calls == []
    assert outputs[0].type == "error"


async def test_explicit_opt_out_runs_unsandboxed(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.setenv("RUNTM_ALLOW_UNSANDBOXED", "1")
    adapter = RecordingAdapter()
    with patch("runtm_sandbox.isolation.srt_available", return_value=False):
        outputs = await collect(make_sandbox(tmp_path), adapter)
    assert [o.type for o in outputs] == ["text"]
    assert adapter.calls[0]["command_wrapper"] is None


async def test_opt_out_does_not_weaken_a_working_sandbox(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.setenv("RUNTM_ALLOW_UNSANDBOXED", "1")
    adapter = RecordingAdapter()
    with patch("runtm_sandbox.isolation.srt_available", return_value=True):
        await collect(make_sandbox(tmp_path), adapter)
    assert adapter.calls[0]["command_wrapper"](["claude"])[0] == "srt"


async def test_missing_workspace_still_reports_the_original_error(tmp_path: Path) -> None:
    sandbox = make_sandbox(tmp_path)
    sandbox.workspace_path = str(tmp_path / "gone")
    adapter = RecordingAdapter()
    outputs = await collect(sandbox, adapter)
    assert adapter.calls == []
    assert "Workspace does not exist" in outputs[0].content


class FakeStream:
    """Stands in for an asyncio StreamReader: async-iterable lines, then EOF."""

    def __init__(self, lines: list[bytes] | None = None) -> None:
        self._lines = list(lines or [])

    def __aiter__(self):
        return self

    async def __anext__(self) -> bytes:
        if not self._lines:
            raise StopAsyncIteration
        return self._lines.pop(0)

    async def read(self) -> bytes:
        return b""


RESULT_LINE = json.dumps({"type": "result", "session_id": "sess_fake", "cost_usd": 0}).encode()


class FakeProcess:
    returncode = 0

    def __init__(self) -> None:
        self.stdout = FakeStream([RESULT_LINE + b"\n"])
        self.stderr = FakeStream()

    async def wait(self) -> int:
        return 0


async def run_adapter(tmp_path: Path, **kwargs) -> tuple:
    captured: dict = {}

    async def fake_exec(*cmd, **popen_kwargs):
        captured["cmd"] = list(cmd)
        captured["kwargs"] = popen_kwargs
        return FakeProcess()

    adapter = ClaudeCodeAdapter()
    with patch("asyncio.create_subprocess_exec", fake_exec):
        outputs = [event async for event in adapter.prompt("hi", tmp_path, **kwargs)]
    assert not [event for event in outputs if event.type == "error"]
    assert [event.type for event in outputs] == ["result"]
    assert adapter.get_result().success
    assert adapter.get_result().session_id == "sess_fake"
    return captured["cmd"], captured["kwargs"]


async def test_adapter_puts_the_prefix_before_claude(tmp_path: Path) -> None:
    cmd, kwargs = await run_adapter(
        tmp_path, command_wrapper=lambda argv: ["srt", "--settings", "/c.json", "--", *argv]
    )
    assert cmd[:5] == ["srt", "--settings", "/c.json", "--", "claude"]
    assert "--dangerously-skip-permissions" in cmd
    assert kwargs["cwd"] == tmp_path
    assert kwargs["stdin"] == asyncio.subprocess.DEVNULL


async def test_adapter_without_prefix_is_unchanged(tmp_path: Path) -> None:
    cmd, _ = await run_adapter(tmp_path, continue_session="sess_1")
    assert cmd[0] == "claude"
    assert cmd[-2:] == ["--resume", "sess_1"]
