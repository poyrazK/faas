from typing import Literal

CreateObjectMultipartUploadRequestIfNoneMatch = Literal["*"]

CREATE_OBJECT_MULTIPART_UPLOAD_REQUEST_IF_NONE_MATCH_VALUES: set[CreateObjectMultipartUploadRequestIfNoneMatch] = {
    "*",
}


def check_create_object_multipart_upload_request_if_none_match(
    value: str,
) -> CreateObjectMultipartUploadRequestIfNoneMatch:
    if value in CREATE_OBJECT_MULTIPART_UPLOAD_REQUEST_IF_NONE_MATCH_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {CREATE_OBJECT_MULTIPART_UPLOAD_REQUEST_IF_NONE_MATCH_VALUES!r}"
    )
