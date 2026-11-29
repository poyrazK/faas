from typing import Literal

ObjectMultipartUploadIfNoneMatch = Literal["*"]

OBJECT_MULTIPART_UPLOAD_IF_NONE_MATCH_VALUES: set[ObjectMultipartUploadIfNoneMatch] = {
    "*",
}


def check_object_multipart_upload_if_none_match(value: str) -> ObjectMultipartUploadIfNoneMatch:
    if value in OBJECT_MULTIPART_UPLOAD_IF_NONE_MATCH_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_MULTIPART_UPLOAD_IF_NONE_MATCH_VALUES!r}")
