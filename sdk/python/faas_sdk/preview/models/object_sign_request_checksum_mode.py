from typing import Literal

ObjectSignRequestChecksumMode = Literal["ENABLED"]

OBJECT_SIGN_REQUEST_CHECKSUM_MODE_VALUES: set[ObjectSignRequestChecksumMode] = {
    "ENABLED",
}


def check_object_sign_request_checksum_mode(value: str) -> ObjectSignRequestChecksumMode:
    if value in OBJECT_SIGN_REQUEST_CHECKSUM_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_SIGN_REQUEST_CHECKSUM_MODE_VALUES!r}")
