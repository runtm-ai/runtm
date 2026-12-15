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


class TestPatternBound:
    """Compiling is bounded before the engine sees the pattern, so these hold
    with or without the regex package."""

    @pytest.mark.parametrize(
        "pattern",
        [
            "a{100000000}",  # short text, enormous pattern
            "a{1001}",
            "(a{50}){50}",
            "((a{10}){10}){11}",
            "(?:ab|cd){600}",
            "a{1,99999}",
            # Groups and alternations count even when they are empty.
            "(){9999}",
            "((){9999}){9999}",
            "(?:){9999}",
            "(|){9999}",
            "(?:|||){400}",
            "(()()){400}",
            "[a-z]{20}" * 60,
        ],
    )
    def test_oversized_patterns_are_refused_quickly(self, pattern: str) -> None:
        started = time.monotonic()
        with pytest.raises(LogSearchError, match="too many times"):
            log_search.bounded_pattern(pattern)
        assert time.monotonic() - started < 0.5

    @pytest.mark.skipif(not log_search.HAS_REGEX_ENGINE, reason="regex package not installed")
    def test_counted_repeat_through_filter_entries_is_a_search_error(self) -> None:
        started = time.monotonic()
        with pytest.raises(LogSearchError):
            run(["a"], "a{100000000}", budget_seconds=0.01)
        assert time.monotonic() - started < 0.5

    @pytest.mark.parametrize(
        "pattern",
        [
            "a{1000}",
            r"\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}",
            r"\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}",
            "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}",
            "(?:GET|POST) /api/v[0-9]+/.*",
            "a{5,}",
            "^(Starting|Warning)",
            r"[^\]]+\]",
        ],
    )
    def test_ordinary_patterns_pass_unchanged(self, pattern: str) -> None:
        assert log_search.bounded_pattern(pattern) == pattern

    @pytest.mark.parametrize(
        "pattern",
        [
            "(?=a)b",
            "(?!a)b",
            "(?<=a)b",
            "(?P<x>a)",
            "(?i)a",
            r"(a)\1",
            r"\p{L}",
            r"\x41",
            r"[\p{L}]",
        ],
    )
    def test_syntax_outside_the_subset_is_refused(self, pattern: str) -> None:
        with pytest.raises(LogSearchError, match="unsupported syntax"):
            log_search.bounded_pattern(pattern)

    def test_deep_nesting_is_refused(self) -> None:
        depth = log_search.MAX_GROUP_DEPTH + 1
        with pytest.raises(LogSearchError, match="too deeply"):
            log_search.bounded_pattern("(" * depth + "a" + ")" * depth)

    def test_a_brace_that_is_not_a_repeat_is_literal_text(self) -> None:
        assert log_search.bounded_pattern('{"level":"error"}') == '\\{"level":"error"}'
        assert log_search.bounded_pattern("error{e<=1}") == "error\\{e<=1}"
        assert log_search.bounded_pattern("{,}") == "\\{,}"

    def test_malformed_patterns_are_left_for_the_engine(self) -> None:
        for pattern in ["(b", "a)", "[abc", "a\\"]:
            assert log_search.bounded_pattern(pattern) == pattern


@pytest.mark.skipif(not log_search.HAS_REGEX_ENGINE, reason="regex package not installed")
class TestBoundedPatternsStillMatch:
    def test_json_log_line_is_found_by_its_literal_text(self) -> None:
        lines = ['{"level":"error","msg":"boom"}', '{"level":"info","msg":"ok"}']
        assert run(lines, '{"level":"error"') == [lines[0]]

    def test_brace_extension_syntax_is_not_interpreted(self) -> None:
        assert run(["errox", "error{e<=1}"], "error{e<=1}") == ["error{e<=1}"]

    def test_counted_repeats_match(self) -> None:
        lines = ["at 2026-01-02 03:04:05 up", "no date here"]
        assert run(lines, r"\d{4}-\d{2}-\d{2} \d{2}:\d{2}") == [lines[0]]

    def test_largest_accepted_pattern_compiles_fast(self) -> None:
        started = time.monotonic()
        assert run(["a" * 1000], "a{1000}") == ["a" * 1000]
        assert time.monotonic() - started < 1
