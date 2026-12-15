"""Log search must stay bounded: the pattern and the log text are both
caller-controlled, and the route runs on the event loop."""

from __future__ import annotations

import time
from dataclasses import dataclass

import pytest

from runtm_api.services import log_search
from runtm_api.services.log_search import LogSearchError, filter_entries


@dataclass
class Entry:
    content: str


def run(entries: list[str], search: str, **kwargs) -> list[str]:
    return [
        e.content
        for e in filter_entries([Entry(c) for c in entries], search, lambda e: e.content, **kwargs)
    ]


LOGS = [
    "Starting build phase",
    "ERROR: database connection refused",
    'GET /api HTTP/1.1" 500 12',
    'GET /ok HTTP/1.1" 200 5',
    "Warning: slow query",
]


class TestSemanticsUnchanged:
    def test_single_term_is_case_insensitive(self) -> None:
        assert run(LOGS, "error") == ["ERROR: database connection refused"]

    def test_comma_separated_terms_are_ored(self) -> None:
        assert run(LOGS, "error, warning") == [
            "ERROR: database connection refused",
            "Warning: slow query",
        ]

    def test_no_match_returns_empty(self) -> None:
        assert run(LOGS, "nonexistent") == []

    def test_invalid_regex_falls_back_to_literal(self) -> None:
        assert run(["a (b", "c"], "(b") == ["a (b"]


@pytest.mark.skipif(not log_search.HAS_REGEX_ENGINE, reason="regex package not installed")
class TestRegex:
    def test_documented_examples_still_work(self) -> None:
        assert run(LOGS, "error.*database") == ["ERROR: database connection refused"]
        assert run(LOGS, r'HTTP/1.1" [45]\d\d') == ['GET /api HTTP/1.1" 500 12']
        assert run(LOGS, r"HTTP.*[45]\d\d") == ['GET /api HTTP/1.1" 500 12']

    def test_alternation_and_anchors(self) -> None:
        assert run(LOGS, "^(Starting|Warning)") == ["Starting build phase", "Warning: slow query"]

    def test_catastrophic_pattern_is_cut_off(self) -> None:
        hostile = "a" * 64 + "!"
        started = time.monotonic()
        with pytest.raises(LogSearchError, match="too long to evaluate"):
            run([hostile], "(a|aa)+$", budget_seconds=0.2)
        assert time.monotonic() - started < 3

    @pytest.mark.parametrize("pattern", ["(a+)+$", "(a*)*$", "(a|a)+$", "(.*a){12}$", "(a|aa)+$"])
    def test_hostile_patterns_always_return_within_the_budget(self, pattern: str) -> None:
        hostile = "a" * 64 + "!"
        started = time.monotonic()
        try:
            run([hostile], pattern, budget_seconds=0.2)
        except LogSearchError:
            pass
        assert time.monotonic() - started < 3

    def test_budget_is_shared_across_entries(self) -> None:
        hostile = "a" * 64 + "!"
        started = time.monotonic()
        with pytest.raises(LogSearchError):
            run([hostile] * 50, "(a|aa)+$", budget_seconds=0.2)
        assert time.monotonic() - started < 3


class TestLimits:
    def test_overlong_search_is_refused(self) -> None:
        with pytest.raises(LogSearchError, match="characters or fewer"):
            run(LOGS, "a" * (log_search.MAX_SEARCH_LENGTH + 1))

    def test_max_length_search_is_accepted(self) -> None:
        assert run(LOGS, "z" * log_search.MAX_SEARCH_LENGTH) == []

    def test_without_engine_regex_is_treated_as_literal(self, monkeypatch) -> None:
        monkeypatch.setattr(log_search, "_regex", None)
        started = time.monotonic()
        assert run(["a" * 64 + "!", "x (a+)+$ y"], "(a+)+$") == ["x (a+)+$ y"]
        assert time.monotonic() - started < 1
