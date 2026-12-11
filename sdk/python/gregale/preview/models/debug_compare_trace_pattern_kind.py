from typing import Literal

DebugCompareTracePatternKind = Literal["other_database", "outbound_http", "postgresql"]

DEBUG_COMPARE_TRACE_PATTERN_KIND_VALUES: set[DebugCompareTracePatternKind] = {
    "other_database",
    "outbound_http",
    "postgresql",
}


def check_debug_compare_trace_pattern_kind(value: str) -> DebugCompareTracePatternKind:
    if value in DEBUG_COMPARE_TRACE_PATTERN_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEBUG_COMPARE_TRACE_PATTERN_KIND_VALUES!r}")
