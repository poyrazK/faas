from typing import Literal

CreateAnalyticsIngestKeyRequestKind = Literal["browser", "server"]

CREATE_ANALYTICS_INGEST_KEY_REQUEST_KIND_VALUES: set[CreateAnalyticsIngestKeyRequestKind] = {
    "browser",
    "server",
}


def check_create_analytics_ingest_key_request_kind(value: str) -> CreateAnalyticsIngestKeyRequestKind:
    if value in CREATE_ANALYTICS_INGEST_KEY_REQUEST_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CREATE_ANALYTICS_INGEST_KEY_REQUEST_KIND_VALUES!r}")
