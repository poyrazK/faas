from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RestoredObjectProbe")


@_attrs_define
class RestoredObjectProbe:
    """Read-only inputs from a checked restore probe file. The stored release policy authorizes the destination, object and
    expiry.

    """

    endpoint: str
    region: str
    bucket: str
    key: str
    sha256: str
    expires_at: datetime.datetime
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        endpoint = self.endpoint

        region = self.region

        bucket = self.bucket

        key = self.key

        sha256 = self.sha256

        expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "endpoint": endpoint,
                "region": region,
                "bucket": bucket,
                "key": key,
                "sha256": sha256,
                "expires_at": expires_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        endpoint = d.pop("endpoint")

        region = d.pop("region")

        bucket = d.pop("bucket")

        key = d.pop("key")

        sha256 = d.pop("sha256")

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        restored_object_probe = cls(
            endpoint=endpoint,
            region=region,
            bucket=bucket,
            key=key,
            sha256=sha256,
            expires_at=expires_at,
        )

        restored_object_probe.additional_properties = d
        return restored_object_probe

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
