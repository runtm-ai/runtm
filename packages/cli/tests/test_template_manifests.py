"""Verify that every scaffolded template ships a valid manifest."""

from pathlib import Path

import pytest

from runtm_shared.manifest import Manifest

REPO_ROOT = Path(__file__).resolve().parents[3]
TEMPLATES_DIR = REPO_ROOT / "templates"


@pytest.mark.parametrize("template", ["backend-service", "static-site", "web-app", "docker"])
def test_shipped_template_manifest_is_valid(template: str) -> None:
    manifest_path = TEMPLATES_DIR / template / "runtm.yaml"
    assert manifest_path.exists(), f"{template} template has no runtm.yaml"
    Manifest.from_file(manifest_path)
