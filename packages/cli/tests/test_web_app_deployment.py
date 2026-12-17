"""Exercise a scaffolded deployment in the existing CLI CI job.

The GitHub-hosted runner provides Node/npm alongside setup-python. This is a
required smoke test: missing build tools must fail instead of silently skipping.
"""

import shutil
import subprocess
from pathlib import Path


def test_web_app_standalone_deployment() -> None:
    root = Path(__file__).resolve().parents[3]
    node = shutil.which("node")
    assert node is not None, "The web-app deployment smoke test requires Node.js and npm"
    subprocess.run(
        [node, str(root / "scripts" / "smoke-web-app.cjs")],
        cwd=root,
        check=True,
        timeout=1200,
    )
