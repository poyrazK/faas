from typing import Literal

ObjectSyncHeadResultStatus = Literal["missing", "observed", "unverified"]

OBJECT_SYNC_HEAD_RESULT_STATUS_VALUES: set[ObjectSyncHeadResultStatus] = {
    "missing",
    "observed",
    "unverified",
}


def check_object_sync_head_result_status(value: str) -> ObjectSyncHeadResultStatus:
    if value in OBJECT_SYNC_HEAD_RESULT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_SYNC_HEAD_RESULT_STATUS_VALUES!r}")
