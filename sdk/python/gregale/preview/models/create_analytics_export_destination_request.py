from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..models.create_analytics_export_destination_request_kind import (
    CreateAnalyticsExportDestinationRequestKind,
    check_create_analytics_export_destination_request_kind,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="CreateAnalyticsExportDestinationRequest")


@_attrs_define
class CreateAnalyticsExportDestinationRequest:
    """Creates a bucket or webhook export. A bucket needs endpoint, bucket, access_key_id and secret_access_key; a webhook
    needs url.

    """

    kind: CreateAnalyticsExportDestinationRequestKind
    name: str
    endpoint: str | Unset = UNSET
    region: str | Unset = UNSET
    bucket: str | Unset = UNSET
    prefix: str | Unset = UNSET
    access_key_id: str | Unset = UNSET
    secret_access_key: str | Unset = UNSET
    url: str | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        name = self.name

        endpoint = self.endpoint

        region = self.region

        bucket = self.bucket

        prefix = self.prefix

        access_key_id = self.access_key_id

        secret_access_key = self.secret_access_key

        url = self.url

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "kind": kind,
                "name": name,
            }
        )
        if endpoint is not UNSET:
            field_dict["endpoint"] = endpoint
        if region is not UNSET:
            field_dict["region"] = region
        if bucket is not UNSET:
            field_dict["bucket"] = bucket
        if prefix is not UNSET:
            field_dict["prefix"] = prefix
        if access_key_id is not UNSET:
            field_dict["access_key_id"] = access_key_id
        if secret_access_key is not UNSET:
            field_dict["secret_access_key"] = secret_access_key
        if url is not UNSET:
            field_dict["url"] = url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_create_analytics_export_destination_request_kind(d.pop("kind"))

        name = d.pop("name")

        endpoint = d.pop("endpoint", UNSET)

        region = d.pop("region", UNSET)

        bucket = d.pop("bucket", UNSET)

        prefix = d.pop("prefix", UNSET)

        access_key_id = d.pop("access_key_id", UNSET)

        secret_access_key = d.pop("secret_access_key", UNSET)

        url = d.pop("url", UNSET)

        create_analytics_export_destination_request = cls(
            kind=kind,
            name=name,
            endpoint=endpoint,
            region=region,
            bucket=bucket,
            prefix=prefix,
            access_key_id=access_key_id,
            secret_access_key=secret_access_key,
            url=url,
        )

        return create_analytics_export_destination_request
