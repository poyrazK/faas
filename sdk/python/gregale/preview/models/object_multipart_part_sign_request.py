from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectMultipartPartSignRequest")


@_attrs_define
class ObjectMultipartPartSignRequest:
    """Requested lifetime for one exact-length part capability."""

    expires_in: int | Unset = 300
    checksum_sha256: str | Unset = UNSET
    """Base64 SHA-256 of the part. Required for SHA-256 sessions and signed into the returned request."""

    def to_dict(self) -> dict[str, Any]:
        expires_in = self.expires_in

        checksum_sha256 = self.checksum_sha256

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if expires_in is not UNSET:
            field_dict["expires_in"] = expires_in
        if checksum_sha256 is not UNSET:
            field_dict["checksum_sha256"] = checksum_sha256

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        expires_in = d.pop("expires_in", UNSET)

        checksum_sha256 = d.pop("checksum_sha256", UNSET)

        object_multipart_part_sign_request = cls(
            expires_in=expires_in,
            checksum_sha256=checksum_sha256,
        )

        return object_multipart_part_sign_request
