from typing import Literal

PreviewRoutePublicationStatus = Literal["published", "queued", "retry_available", "superseded"]

PREVIEW_ROUTE_PUBLICATION_STATUS_VALUES: set[PreviewRoutePublicationStatus] = {
    "published",
    "queued",
    "retry_available",
    "superseded",
}


def check_preview_route_publication_status(value: str) -> PreviewRoutePublicationStatus:
    if value in PREVIEW_ROUTE_PUBLICATION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_ROUTE_PUBLICATION_STATUS_VALUES!r}")
