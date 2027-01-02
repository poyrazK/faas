from typing import Literal

InsightImportStatus = Literal["complete", "deleting", "running"]

INSIGHT_IMPORT_STATUS_VALUES: set[InsightImportStatus] = {
    "complete",
    "deleting",
    "running",
}


def check_insight_import_status(value: str) -> InsightImportStatus:
    if value in INSIGHT_IMPORT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_IMPORT_STATUS_VALUES!r}")
