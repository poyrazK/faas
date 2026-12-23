from typing import Literal

BatchBucketObjectSyncHeadTagScope = Literal["current", "versioned"]

BATCH_BUCKET_OBJECT_SYNC_HEAD_TAG_SCOPE_VALUES: set[BatchBucketObjectSyncHeadTagScope] = {
    "current",
    "versioned",
}


def check_batch_bucket_object_sync_head_tag_scope(value: str) -> BatchBucketObjectSyncHeadTagScope:
    if value in BATCH_BUCKET_OBJECT_SYNC_HEAD_TAG_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {BATCH_BUCKET_OBJECT_SYNC_HEAD_TAG_SCOPE_VALUES!r}")
