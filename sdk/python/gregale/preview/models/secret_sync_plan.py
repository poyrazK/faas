from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="SecretSyncPlan")


@_attrs_define
class SecretSyncPlan:
    """A run's plan, key names only."""

    create: list[str]
    update: list[str]
    adopt: list[str]
    remove: list[str]
    skipped_existing: list[str]
    skipped_invalid: list[str]
    skipped_empty: list[str]
    duplicates: list[str]
    too_large: list[str]
    large_removal: bool
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        create = self.create

        update = self.update

        adopt = self.adopt

        remove = self.remove

        skipped_existing = self.skipped_existing

        skipped_invalid = self.skipped_invalid

        skipped_empty = self.skipped_empty

        duplicates = self.duplicates

        too_large = self.too_large

        large_removal = self.large_removal

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "create": create,
                "update": update,
                "adopt": adopt,
                "remove": remove,
                "skipped_existing": skipped_existing,
                "skipped_invalid": skipped_invalid,
                "skipped_empty": skipped_empty,
                "duplicates": duplicates,
                "too_large": too_large,
                "large_removal": large_removal,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        create = cast(list[str], d.pop("create"))

        update = cast(list[str], d.pop("update"))

        adopt = cast(list[str], d.pop("adopt"))

        remove = cast(list[str], d.pop("remove"))

        skipped_existing = cast(list[str], d.pop("skipped_existing"))

        skipped_invalid = cast(list[str], d.pop("skipped_invalid"))

        skipped_empty = cast(list[str], d.pop("skipped_empty"))

        duplicates = cast(list[str], d.pop("duplicates"))

        too_large = cast(list[str], d.pop("too_large"))

        large_removal = d.pop("large_removal")

        secret_sync_plan = cls(
            create=create,
            update=update,
            adopt=adopt,
            remove=remove,
            skipped_existing=skipped_existing,
            skipped_invalid=skipped_invalid,
            skipped_empty=skipped_empty,
            duplicates=duplicates,
            too_large=too_large,
            large_removal=large_removal,
        )

        secret_sync_plan.additional_properties = d
        return secret_sync_plan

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
