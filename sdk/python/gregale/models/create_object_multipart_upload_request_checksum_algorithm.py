from typing import Literal

CreateObjectMultipartUploadRequestChecksumAlgorithm = Literal["SHA256"]

CREATE_OBJECT_MULTIPART_UPLOAD_REQUEST_CHECKSUM_ALGORITHM_VALUES: set[
    CreateObjectMultipartUploadRequestChecksumAlgorithm
] = {
    "SHA256",
}


def check_create_object_multipart_upload_request_checksum_algorithm(
    value: str,
) -> CreateObjectMultipartUploadRequestChecksumAlgorithm:
    if value in CREATE_OBJECT_MULTIPART_UPLOAD_REQUEST_CHECKSUM_ALGORITHM_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {CREATE_OBJECT_MULTIPART_UPLOAD_REQUEST_CHECKSUM_ALGORITHM_VALUES!r}"
    )
