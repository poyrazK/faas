from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectDerivePurgeRequest")


@_attrs_define
class ObjectDerivePurgeRequest:
    """Which of a rule's rendered objects to delete, one page at a time."""

    source: str | Unset = UNSET
    dry_run: bool | Unset = UNSET
    after: str | Unset = UNSET
    """Resume after the key returned in the previous result's next field."""

    def to_dict(self) -> dict[str, Any]:
        source = self.source

        dry_run = self.dry_run

        after = self.after

        field_dict: dict[str, Any] = {}

        field_dict.update({})
        if source is not UNSET:
            field_dict["source"] = source
        if dry_run is not UNSET:
            field_dict["dry_run"] = dry_run
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        source = d.pop("source", UNSET)

        dry_run = d.pop("dry_run", UNSET)

        after = d.pop("after", UNSET)

        object_derive_purge_request = cls(
            source=source,
            dry_run=dry_run,
            after=after,
        )

        return object_derive_purge_request
