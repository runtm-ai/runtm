"""Route-level: GET /v0/deployments/{id}/logs?search=... with the db stubbed.

The unit tests cover the matcher; these cover what a caller sees through the
route, including the 400 for a search the API refuses to evaluate.
"""

from __future__ import annotations

import time
from datetime import datetime, timezone
from types import SimpleNamespace
from unittest.mock import MagicMock

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from runtm_api.services import log_search
from runtm_shared.types import AuthContext, DeploymentState, LogType

LINES = [
    "Starting build phase",
    "ERROR: database connection refused",
    'GET /api HTTP/1.1" 500 12',
    'GET /ok HTTP/1.1" 200 5',
    "Warning: slow query",
]


@pytest.fixture
def get_logs(monkeypatch):
    from runtm_api.auth import get_auth_context
    from runtm_api.db import get_db
    from runtm_api.routes import deployments as routes
    from runtm_api.routes import deployments_router

    lines = list(LINES)
    now = datetime.now(timezone.utc)

    db = MagicMock()
    db.query.return_value.filter.return_value.order_by.return_value.all.side_effect = lambda: [
        SimpleNamespace(log_type=LogType.BUILD, content=c, created_at=now) for c in lines
    ]

    deployment = SimpleNamespace(id="row-1", state=DeploymentState.BUILDING, provider_resource=None)
    repo = MagicMock()
    repo.get_by_deployment_id.return_value = deployment
    monkeypatch.setattr(routes, "DeploymentRepository", lambda _db, _tenant: repo)

    app = FastAPI()
    app.include_router(deployments_router)
    app.dependency_overrides[get_db] = lambda: db
    app.dependency_overrides[get_auth_context] = lambda: AuthContext(
        token="t", tenant_id="tenant-a", principal_id="user-a", scopes={"read"}
    )
    client = TestClient(app, raise_server_exceptions=False)

    def call(search: str | None = None, *, content: list[str] | None = None):
        if content is not None:
            lines[:] = content
        params = {} if search is None else {"search": search}
        return client.get("/v0/deployments/dep_abc123/logs", params=params)

    return call


def contents(response) -> list[str]:
    assert response.status_code == 200, response.text
    return [entry["content"] for entry in response.json()["logs"]]


def test_no_search_returns_every_line(get_logs) -> None:
    assert contents(get_logs()) == LINES


def test_plain_term_filters(get_logs) -> None:
    assert contents(get_logs("error")) == ["ERROR: database connection refused"]


def test_comma_terms_are_ored(get_logs) -> None:
    assert contents(get_logs("error,warning")) == [
        "ERROR: database connection refused",
        "Warning: slow query",
    ]


def test_invalid_regex_is_matched_as_text(get_logs) -> None:
    assert contents(get_logs("[unclosed", content=["a [unclosed bracket", "other"])) == [
        "a [unclosed bracket"
    ]


@pytest.mark.skipif(not log_search.HAS_REGEX_ENGINE, reason="regex package not installed")
def test_regex_filters(get_logs) -> None:
    assert contents(get_logs(r'HTTP/1.1" [45]\d\d')) == ['GET /api HTTP/1.1" 500 12']


def test_overlong_search_is_a_400(get_logs) -> None:
    response = get_logs("a" * (log_search.MAX_SEARCH_LENGTH + 1))
    assert response.status_code == 400, response.text
    assert response.json()["detail"]["code"] == "invalid_search"


@pytest.mark.skipif(not log_search.HAS_REGEX_ENGINE, reason="regex package not installed")
def test_backtracking_pattern_is_a_400_not_a_hang(get_logs) -> None:
    started = time.monotonic()
    response = get_logs("(a|aa)+$", content=["a" * 64 + "!"])
    elapsed = time.monotonic() - started
    assert response.status_code == 400, response.text
    assert response.json()["detail"]["code"] == "invalid_search"
    assert elapsed < 5


@pytest.mark.skipif(not log_search.HAS_REGEX_ENGINE, reason="regex package not installed")
@pytest.mark.parametrize(
    "search",
    ["a{100000000}", "(a{50}){50}", "(?=a)b", "(){9999}", "((){9999}){9999}", "(?:|){9999}"],
)
def test_pattern_the_api_will_not_compile_is_a_400(get_logs, search: str) -> None:
    started = time.monotonic()
    response = get_logs(search)
    assert response.status_code == 400, response.text
    assert response.json()["detail"]["code"] == "invalid_search"
    assert time.monotonic() - started < 2
