from typing import Literal

AnalyticsIngestKeyKind = Literal["browser", "server"]

ANALYTICS_INGEST_KEY_KIND_VALUES: set[AnalyticsIngestKeyKind] = {
    "browser",
    "server",
}


def check_analytics_ingest_key_kind(value: str) -> AnalyticsIngestKeyKind:
    if value in ANALYTICS_INGEST_KEY_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ANALYTICS_INGEST_KEY_KIND_VALUES!r}")
