"""An Idempotency-Key is caller-chosen, so it must only ever resolve to a
deployment of the tenant that sent it."""

from __future__ import annotations

import uuid
from datetime import datetime, timedelta, timezone

from runtm_api.db.models import Deployment, IdempotencyKey
from runtm_api.services.idempotency import IdempotencyService


class FakeQuery:
    def __init__(self, rows):
        self.rows = list(rows)

    def filter(self, *criteria):
        rows = self.rows
        for criterion in criteria:
            column = criterion.left.key
            value = criterion.right.value
            op = criterion.operator.__name__
            if op == "eq":
                rows = [r for r in rows if getattr(r, column) == value]
            elif op == "gt":
                rows = [r for r in rows if getattr(r, column) > value]
            else:  # pragma: no cover
                raise AssertionError(f"unexpected operator {op}")
        return FakeQuery(rows)

    def first(self):
        return self.rows[0] if self.rows else None


class FakeSession:
    def __init__(self):
        self.rows: dict[type, list] = {IdempotencyKey: [], Deployment: []}

    def query(self, model):
        return FakeQuery(self.rows[model])

    def add(self, obj):
        if isinstance(obj, IdempotencyKey):
            assert all(r.key != obj.key for r in self.rows[IdempotencyKey]), "unique(key) violated"
        self.rows[type(obj)].append(obj)

    def flush(self):
        pass


def make_deployment(db: FakeSession, tenant_id: str) -> Deployment:
    dep = Deployment(
        id=uuid.uuid4(), deployment_id=f"dep_{uuid.uuid4().hex[:12]}", tenant_id=tenant_id
    )
    db.add(dep)
    return dep


def test_same_tenant_gets_its_deployment_back() -> None:
    db = FakeSession()
    dep = make_deployment(db, "tenant-a")
    IdempotencyService(db, "tenant-a").store_key("deploy-1", dep.id)
    assert IdempotencyService(db, "tenant-a").get_existing_deployment("deploy-1") is dep


def test_other_tenant_with_same_key_gets_nothing() -> None:
    db = FakeSession()
    dep = make_deployment(db, "tenant-a")
    IdempotencyService(db, "tenant-a").store_key("deploy-1", dep.id)
    assert IdempotencyService(db, "tenant-b").get_existing_deployment("deploy-1") is None


def test_two_tenants_can_store_the_same_key() -> None:
    db = FakeSession()
    dep_a = make_deployment(db, "tenant-a")
    dep_b = make_deployment(db, "tenant-b")
    IdempotencyService(db, "tenant-a").store_key("deploy-1", dep_a.id)
    IdempotencyService(db, "tenant-b").store_key("deploy-1", dep_b.id)  # no unique violation
    assert IdempotencyService(db, "tenant-a").get_existing_deployment("deploy-1") is dep_a
    assert IdempotencyService(db, "tenant-b").get_existing_deployment("deploy-1") is dep_b


def test_tenant_and_key_boundaries_cannot_be_shifted() -> None:
    a = IdempotencyService(FakeSession(), "ab")._scoped_key("c")
    b = IdempotencyService(FakeSession(), "a")._scoped_key("bc")
    c = IdempotencyService(FakeSession(), "a:b")._scoped_key("c")
    d = IdempotencyService(FakeSession(), "a")._scoped_key("b:c")
    assert len({a, b, c, d}) == 4


def test_stored_key_fits_the_column_for_any_header_length() -> None:
    db = FakeSession()
    dep = make_deployment(db, "tenant-a")
    record = IdempotencyService(db, "tenant-a").store_key("k" * 5000, dep.id)
    assert len(record.key) == 64
    assert IdempotencyKey.__table__.c.key.type.length == 64


def test_record_pointing_at_another_tenants_deployment_is_not_returned() -> None:
    """Belt and braces: even a mis-stored record cannot cross tenants."""
    db = FakeSession()
    dep_b = make_deployment(db, "tenant-b")
    svc = IdempotencyService(db, "tenant-a")
    db.add(
        IdempotencyKey(
            key=svc._scoped_key("deploy-1"),
            deployment_id=dep_b.id,
            expires_at=datetime.now(timezone.utc) + timedelta(hours=1),
        )
    )
    assert svc.get_existing_deployment("deploy-1") is None


def test_expired_key_is_ignored() -> None:
    db = FakeSession()
    dep = make_deployment(db, "tenant-a")
    svc = IdempotencyService(db, "tenant-a")
    record = svc.store_key("deploy-1", dep.id)
    record.expires_at = datetime.now(timezone.utc) - timedelta(seconds=1)
    assert svc.get_existing_deployment("deploy-1") is None
