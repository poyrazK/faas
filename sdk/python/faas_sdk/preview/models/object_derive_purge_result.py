from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectDerivePurgeResult")


@_attrs_define
class ObjectDerivePurgeResult:
    """One page of a purge, listing the rendered keys it deleted or would delete."""

    rule: str
    keys: list[str]
    deleted: int
    skipped: int
    """Keys kept because another object replaced the render."""
    dry_run: bool | Unset = UNSET
    truncated: bool | Unset = UNSET
    next_: str | Unset = UNSET
    """Pass as after to continue a truncated purge."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule = self.rule

        keys = self.keys

        deleted = self.deleted

        skipped = self.skipped

        dry_run = self.dry_run

        truncated = self.truncated

        next_ = self.next_

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule": rule,
                "keys": keys,
                "deleted": deleted,
                "skipped": skipped,
            }
        )
        if dry_run is not UNSET:
            field_dict["dry_run"] = dry_run
        if truncated is not UNSET:
            field_dict["truncated"] = truncated
        if next_ is not UNSET:
            field_dict["next"] = next_

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        rule = d.pop("rule")

        keys = cast(list[str], d.pop("keys"))

        deleted = d.pop("deleted")

        skipped = d.pop("skipped")

        dry_run = d.pop("dry_run", UNSET)

        truncated = d.pop("truncated", UNSET)

        next_ = d.pop("next", UNSET)

        object_derive_purge_result = cls(
            rule=rule,
            keys=keys,
            deleted=deleted,
            skipped=skipped,
            dry_run=dry_run,
            truncated=truncated,
            next_=next_,
        )

        object_derive_purge_result.additional_properties = d
        return object_derive_purge_result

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
