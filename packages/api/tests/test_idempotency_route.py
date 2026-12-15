"""Route-level: POST /v0/deployments with an Idempotency-Key, authenticated the
way a proxy in front of the API does it (single-tenant secret plus a trusted
X-Tenant-Id header). Storage, queue and db are stubbed; the key store is an
in-memory dict behind the real scoping.
"""

from __future__ import annotations

import io
import zipfile
from datetime import datetime, timezone
from unittest.mock import MagicMock

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from runtm_api.services.idempotency import IdempotencyService

SECRET = "s" * 40
MANIFEST = b"name: wallets-proto\ntemplate: docker\nport: 8080\n"


def _zip() -> bytes:
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as z:
        z.writestr("Dockerfile", "FROM scratch\n")
    return buf.getvalue()


@pytest.fixture
def harness(monkeypatch):
    from runtm_api.core.config import AuthMode, get_settings
    from runtm_api.db import get_db
    from runtm_api.routes import deployments as routes
    from runtm_api.routes import deployments_router
    from runtm_api.services import policy as policy_mod
    from runtm_shared import redis as redis_mod
    from runtm_shared import storage as storage_mod

    db = MagicMock()
    q = db.query.return_value.filter.return_value
    q.scalar.return_value = 0
    q.order_by.return_value.with_for_update.return_value.first.return_value = None
    q.with_for_update.return_value.first.return_value = None

    created = []

    def _stamp(obj):  # a real INSERT would fill these; from_db needs them
        now = datetime.now(timezone.utc)
        obj.created_at = obj.updated_at = now
        obj.ready_at = obj.url = obj.error_message = None
        obj.provider_resource = obj.discovery_json = None
        created.append(obj)

    db.add.side_effect = _stamp

    stored: dict[str, object] = {}
    by_row_id: dict[object, object] = {}
    tenants_seen: list[str] = []

    class DictBackedService(IdempotencyService):
        def __init__(self, db, tenant_id):
            super().__init__(db, tenant_id)
            tenants_seen.append(tenant_id)

        def get_existing_deployment(self, idempotency_key):
            return stored.get(self._scoped_key(idempotency_key))

        def store_key(self, idempotency_key, deployment_id):
            stored[self._scoped_key(idempotency_key)] = by_row_id[deployment_id]

    monkeypatch.setattr(routes, "IdempotencyService", DictBackedService)

    def _flush():
        for obj in created:
            by_row_id[obj.id] = obj

    db.flush.side_effect = _flush

    enqueue = MagicMock()
    monkeypatch.setattr(storage_mod, "get_artifact_store", lambda **_: MagicMock())
    monkeypatch.setattr(redis_mod, "get_redis_client_or_warn", lambda: None)
    monkeypatch.setattr("runtm_api.services.queue.enqueue_deployment", enqueue)
    provider = MagicMock()
    provider.check_deploy.return_value = policy_mod.PolicyCheckResult(allowed=True)
    monkeypatch.setattr(policy_mod, "get_policy_provider", lambda: provider)

    settings = MagicMock()
    settings.auth_mode = AuthMode.SINGLE_TENANT
    settings.api_secret = SECRET
    settings.trust_tenant_header = True
    settings.debug = False

    app = FastAPI()
    app.include_router(deployments_router)
    app.dependency_overrides[get_db] = lambda: db
    app.dependency_overrides[get_settings] = lambda: settings
    client = TestClient(app, raise_server_exceptions=False)

    def post(tenant: str, key: str | None):
        headers = {"Authorization": f"Bearer {SECRET}", "X-Tenant-Id": tenant}
        if key is not None:
            headers["Idempotency-Key"] = key
        return client.post(
            "/v0/deployments",
            headers=headers,
            files={"manifest": ("runtm.yaml", MANIFEST), "artifact": ("artifact.zip", _zip())},
        )

    return post, enqueue, tenants_seen


def test_same_tenant_retry_returns_the_first_deployment(harness) -> None:
    post, enqueue, _ = harness
    first = post("org-a", "deploy-1")
    assert first.status_code == 201, first.text
    retry = post("org-a", "deploy-1")
    assert retry.status_code == 201, retry.text
    assert retry.json()["deployment_id"] == first.json()["deployment_id"]
    assert enqueue.call_count == 1


def test_other_tenant_with_the_same_key_gets_its_own_deployment(harness) -> None:
    post, enqueue, tenants_seen = harness
    first = post("org-a", "deploy-1")
    other = post("org-b", "deploy-1")
    assert first.status_code == 201, first.text
    assert other.status_code == 201, other.text
    assert other.json()["deployment_id"] != first.json()["deployment_id"]
    assert enqueue.call_count == 2
    assert set(tenants_seen) == {"org-a", "org-b"}


def test_no_key_never_touches_the_key_store(harness) -> None:
    post, enqueue, tenants_seen = harness
    assert post("org-a", None).status_code == 201
    assert post("org-a", None).status_code == 201
    assert enqueue.call_count == 2
    assert tenants_seen == []
