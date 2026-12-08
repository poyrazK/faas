from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.analytics_ingest_key_kind import AnalyticsIngestKeyKind, check_analytics_ingest_key_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="AnalyticsIngestKey")


@_attrs_define
class AnalyticsIngestKey:
    """An analytics ingest key; key is set only in the response that created it."""

    id: UUID
    kind: AnalyticsIngestKeyKind
    name: str
    key_prefix: str
    allowed_origins: list[str]
    created_at: datetime.datetime
    last_used_at: datetime.datetime | Unset = UNSET
    key: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        kind: str = self.kind

        name = self.name

        key_prefix = self.key_prefix

        allowed_origins = self.allowed_origins

        created_at = self.created_at.isoformat()

        last_used_at: str | Unset = UNSET
        if not isinstance(self.last_used_at, Unset):
            last_used_at = self.last_used_at.isoformat()

        key = self.key

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "kind": kind,
                "name": name,
                "key_prefix": key_prefix,
                "allowed_origins": allowed_origins,
                "created_at": created_at,
            }
        )
        if last_used_at is not UNSET:
            field_dict["last_used_at"] = last_used_at
        if key is not UNSET:
            field_dict["key"] = key

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        kind = check_analytics_ingest_key_kind(d.pop("kind"))

        name = d.pop("name")

        key_prefix = d.pop("key_prefix")

        allowed_origins = cast(list[str], d.pop("allowed_origins"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        _last_used_at = d.pop("last_used_at", UNSET)
        last_used_at: datetime.datetime | Unset
        if isinstance(_last_used_at, Unset):
            last_used_at = UNSET
        else:
            last_used_at = datetime.datetime.fromisoformat(_last_used_at)

        key = d.pop("key", UNSET)

        analytics_ingest_key = cls(
            id=id,
            kind=kind,
            name=name,
            key_prefix=key_prefix,
            allowed_origins=allowed_origins,
            created_at=created_at,
            last_used_at=last_used_at,
            key=key,
        )

        analytics_ingest_key.additional_properties = d
        return analytics_ingest_key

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
