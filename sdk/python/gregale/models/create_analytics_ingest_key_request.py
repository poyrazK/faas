from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define

from ..models.create_analytics_ingest_key_request_kind import (
    CreateAnalyticsIngestKeyRequestKind,
    check_create_analytics_ingest_key_request_kind,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="CreateAnalyticsIngestKeyRequest")


@_attrs_define
class CreateAnalyticsIngestKeyRequest:
    """Creates an analytics ingest key."""

    kind: CreateAnalyticsIngestKeyRequestKind
    name: str
    allowed_origins: list[str] | Unset = UNSET
    """Browser keys only: 1 to 10 origins, scheme://host[:port]."""

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        name = self.name

        allowed_origins: list[str] | Unset = UNSET
        if not isinstance(self.allowed_origins, Unset):
            allowed_origins = self.allowed_origins

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "kind": kind,
                "name": name,
            }
        )
        if allowed_origins is not UNSET:
            field_dict["allowed_origins"] = allowed_origins

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_create_analytics_ingest_key_request_kind(d.pop("kind"))

        name = d.pop("name")

        allowed_origins = cast(list[str], d.pop("allowed_origins", UNSET))

        create_analytics_ingest_key_request = cls(
            kind=kind,
            name=name,
            allowed_origins=allowed_origins,
        )

        return create_analytics_ingest_key_request
