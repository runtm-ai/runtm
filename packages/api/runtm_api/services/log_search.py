"""Bounded search over deployment logs.

The search term comes from the caller and the log text comes from the caller's
own build output, so both sides of a regex match are user-controlled. Python's
``re`` has no way to stop a match that backtracks exponentially, and the logs
route is async: one such request would hold the worker's event loop until the
process is restarted.

Two things are bounded:

- Compiling. A short pattern can describe a huge one (``a{100000000}``), and
  the engine builds it in full before any deadline applies. ``bounded_pattern``
  accepts a small, common subset of regex syntax and rejects a pattern whose
  expanded size is over ``MAX_PATTERN_SIZE``, so compile time and memory are
  capped by construction.
- Matching. It runs on the ``regex`` engine with a wall-clock budget. Where
  that package is not installed, a pattern is matched as literal text instead,
  so the route degrades rather than becoming unbounded.
"""

from __future__ import annotations

import re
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

# Upper bound on a pattern's size once counted repeats are expanded: the sum
# of its items (each character, class, group and alternation counts one), each
# multiplied by the repeats around it. Compiling at this
# size takes a few milliseconds and a few megabytes.
MAX_PATTERN_SIZE = 1000

# Deepest group nesting accepted.
MAX_GROUP_DEPTH = 16

_REGEX_METACHARS = frozenset(r".*+?^${}[]|()\\")

# Letters allowed after a backslash. Any other letter or digit is refused:
# backreferences, named classes and the engine's extensions are not needed to
# search logs, and are not covered by the size bound below.
_ALLOWED_ESCAPE_LETTERS = frozenset("dDwWsSbBAZntrfv")

# {m}, {m,}, {,n} or {m,n}. Matched with the stdlib on this fixed pattern.
_COUNTED_REPEAT = re.compile(r"\{(\d*)(?:(,)(\d*))?\}")


class LogSearchError(ValueError):
    """The search term cannot be evaluated safely. Message is caller-safe."""


def looks_like_regex(search: str) -> bool:
    """Whether the term contains regex metacharacters."""
    return any(c in _REGEX_METACHARS for c in search)


def _check_escape(pattern: str, i: int) -> None:
    """Refuse an escape outside the supported subset. ``pattern[i]`` is the
    backslash; a trailing backslash is left for the engine to report."""
    if i + 1 < len(pattern):
        char = pattern[i + 1]
        if char.isalnum() and char not in _ALLOWED_ESCAPE_LETTERS:
            raise LogSearchError(f"search pattern uses unsupported syntax: \\{char}")


def bounded_pattern(pattern: str) -> str:
    """Check ``pattern`` against the supported subset and its size bound, and
    return the text to hand to the engine.

    Supported: literals, ``.``, ``^ $``, ``|``, ``* + ?``, ``[...]`` classes,
    plain and ``(?:...)`` groups, counted repeats, and the escapes in
    ``_ALLOWED_ESCAPE_LETTERS`` plus escaped punctuation.

    The returned text differs from the input in one way: a ``{`` that does not
    start a counted repeat is escaped, so it is always literal text (as it is
    in ``re``) and never one of the engine's own brace extensions.

    A malformed pattern (unbalanced brackets, a dangling backslash) passes
    through; the engine rejects it and the caller falls back to literal text.

    Raises:
        LogSearchError: Unsupported syntax, nesting too deep, or an expanded
            size over ``MAX_PATTERN_SIZE``.
    """
    out: list[str] = []
    stack: list[int] = []  # size of each enclosing sequence so far
    size = 0  # expanded size of the current sequence
    last = 0  # expanded size of the item a repeat would apply to
    i = 0
    n = len(pattern)

    while i < n:
        char = pattern[i]
        start = i

        if char == "\\":
            _check_escape(pattern, i)
            i += 2
            last = 1
            size += 1

        elif char == "[":
            i += 1
            if pattern[i : i + 1] == "^":
                i += 1
            if pattern[i : i + 1] == "]":
                i += 1
            while i < n and pattern[i] != "]":
                if pattern[i] == "\\":
                    _check_escape(pattern, i)
                    i += 1
                i += 1
            i += 1  # the closing bracket
            last = 1
            size += 1

        elif char == "(":
            if pattern[i + 1 : i + 2] == "?":
                if pattern[i + 1 : i + 3] != "?:":
                    raise LogSearchError("search pattern uses unsupported syntax: (?...)")
                i += 3
            else:
                i += 1
            stack.append(size)
            if len(stack) > MAX_GROUP_DEPTH:
                raise LogSearchError("search pattern nests groups too deeply")
            # A group costs something even when empty: the engine emits
            # operations for the group itself, and repeats them.
            size = 1
            last = 0

        elif char == ")":
            i += 1
            if stack:
                last = size
                size += stack.pop()
            else:
                last = 0

        elif char == "{":
            repeat = _COUNTED_REPEAT.match(pattern, i)
            if repeat and (repeat.group(1) or repeat.group(3)):
                low, comma, high = repeat.groups()
                # {m,} loops rather than expands, so only m counts.
                digits = (high if comma else low) or low or "0"
                if len(digits) > 4:
                    raise LogSearchError("search pattern repeats too many times")
                count = max(int(digits), 1)
                size += last * (count - 1)
                last *= count
                i = repeat.end()
            else:
                out.append("\\{")
                i += 1
                last = 1
                size += 1
                continue

        elif char == "|":
            i += 1
            last = 0
            size += 1

        elif char in "*+?":
            i += 1

        else:
            i += 1
            last = 1
            size += 1

        if size + sum(stack) > MAX_PATTERN_SIZE:
            raise LogSearchError("search pattern repeats too many times")
        out.append(pattern[start:i])

    return "".join(out)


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
        LogSearchError: If the term is too long, the pattern is outside the
            supported subset or over its size bound, or matching exceeds its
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
        pattern = _regex.compile(bounded_pattern(search), _regex.IGNORECASE)
    except _regex.error:
        return _literal_filter(entries, search, text_of)
    except (MemoryError, RecursionError, OverflowError):
        # bounded_pattern keeps compilation small; this is a backstop only.
        raise LogSearchError("search pattern is too large to evaluate") from None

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
