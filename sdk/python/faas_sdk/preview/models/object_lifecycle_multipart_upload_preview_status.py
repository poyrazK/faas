from typing import Literal

ObjectLifecycleMultipartUploadPreviewStatus = Literal["busy", "eligible"]

OBJECT_LIFECYCLE_MULTIPART_UPLOAD_PREVIEW_STATUS_VALUES: set[ObjectLifecycleMultipartUploadPreviewStatus] = {
    "busy",
    "eligible",
}


def check_object_lifecycle_multipart_upload_preview_status(value: str) -> ObjectLifecycleMultipartUploadPreviewStatus:
    if value in OBJECT_LIFECYCLE_MULTIPART_UPLOAD_PREVIEW_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_MULTIPART_UPLOAD_PREVIEW_STATUS_VALUES!r}"
    )
