from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_recovery_validation_retention_snapshots_additional_property import (
        ReleaseRecoveryValidationRetentionSnapshotsAdditionalProperty,
    )


T = TypeVar("T", bound="ReleaseRecoveryValidationRetentionSnapshots")


@_attrs_define
class ReleaseRecoveryValidationRetentionSnapshots:
    """Saved aggregate retention comparisons keyed by segment index and then follow-up days."""

    additional_properties: dict[str, ReleaseRecoveryValidationRetentionSnapshotsAdditionalProperty] = _attrs_field(
        init=False, factory=dict
    )

    def to_dict(self) -> dict[str, Any]:

        field_dict: dict[str, Any] = {}
        for prop_name, prop in self.additional_properties.items():
            field_dict[prop_name] = prop.to_dict()

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_recovery_validation_retention_snapshots_additional_property import (
            ReleaseRecoveryValidationRetentionSnapshotsAdditionalProperty,
        )

        d = dict(src_dict)
        release_recovery_validation_retention_snapshots = cls()

        additional_properties = {}
        for prop_name, prop_dict in d.items():
            additional_property = ReleaseRecoveryValidationRetentionSnapshotsAdditionalProperty.from_dict(prop_dict)

            additional_properties[prop_name] = additional_property

        release_recovery_validation_retention_snapshots.additional_properties = additional_properties
        return release_recovery_validation_retention_snapshots

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> ReleaseRecoveryValidationRetentionSnapshotsAdditionalProperty:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: ReleaseRecoveryValidationRetentionSnapshotsAdditionalProperty) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
