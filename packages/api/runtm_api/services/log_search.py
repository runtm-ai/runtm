"""Bounded search over deployment logs.

The search term comes from the caller and the log text comes from the caller's
own build output, so both sides of a regex match are user-controlled. Python's
``re`` has no way to stop a match that backtracks exponentially, and the logs
route is async: one such request would hold the worker's event loop until the
process is restarted.

Regex search therefore runs on the ``regex`` engine with a wall-clock budget.
Where that package is not installed, a pattern is matched as literal text
instead, so the route degrades rather than becoming unbounded.
"""

from __future__ import annotations

import time
from collections.abc import Iterable
from typing import Callable, TypeVar

try:  # pragma: no cover - exercised through HAS_REGEX_ENGINE
    import regex as _regex
except ImportError:  # pragma: no cover
    _regex = None

T = TypeVar("T")

HAS_REGEX_ENGINE = _regex is not None

# Longest search term accepted. Real searches are a few words.
MAX_SEARCH_LENGTH = 256

# Total wall-clock budget for one regex search across all log entries.
REGEX_BUDGET_SECONDS = 1.0

_REGEX_METACHARS = frozenset(r".*+?^${}[]|()\\")


class LogSearchError(ValueError):
    """The search term cannot be evaluated safely. Message is caller-safe."""


def looks_like_regex(search: str) -> bool:
    """Whether the term contains regex metacharacters."""
    return any(c in _REGEX_METACHARS for c in search)


def _literal_filter(entries: Iterable[T], search: str, text_of: Callable[[T], str]) -> list[T]:
    needle = search.lower()
    return [entry for entry in entries if needle in text_of(entry).lower()]


def filter_entries(
    entries: Iterable[T],
    search: str,
    text_of: Callable[[T], str],
    *,
    budget_seconds: float = REGEX_BUDGET_SECONDS,
) -> list[T]:
    """Return the entries whose text matches ``search``.

    Semantics (unchanged from the original route):
        - contains regex metacharacters: case-insensitive regex search;
          an invalid pattern falls back to a literal substring match
        - otherwise: comma-separated terms, OR-ed, case-insensitive

    Raises:
        LogSearchError: If the term is too long or the regex exceeds its
            time budget.
    """
    if len(search) > MAX_SEARCH_LENGTH:
        raise LogSearchError(f"search must be {MAX_SEARCH_LENGTH} characters or fewer")

    entries = list(entries)

    if not looks_like_regex(search):
        terms = [t.strip().lower() for t in search.split(",")]
        return [entry for entry in entries if any(term in text_of(entry).lower() for term in terms)]

    if _regex is None:
        return _literal_filter(entries, search, text_of)

    try:
        pattern = _regex.compile(search, _regex.IGNORECASE)
    except _regex.error:
        return _literal_filter(entries, search, text_of)

    deadline = time.monotonic() + budget_seconds
    matched: list[T] = []
    for entry in entries:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise LogSearchError("search pattern took too long to evaluate; simplify it")
        try:
            if pattern.search(text_of(entry), timeout=remaining):
                matched.append(entry)
        except TimeoutError:
            raise LogSearchError("search pattern took too long to evaluate; simplify it") from None
    return matched
