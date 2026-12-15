from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_feature_flags_status import (
    ReleaseDiffFeatureFlagsStatus,
    check_release_diff_feature_flags_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_feature_flag_change import ReleaseDiffFeatureFlagChange
    from ..models.release_diff_feature_flag_evidence import ReleaseDiffFeatureFlagEvidence


T = TypeVar("T", bound="ReleaseDiffFeatureFlags")


@_attrs_define
class ReleaseDiffFeatureFlags:
    """Redacted changes to the published flag bundles pinned at first traffic for the selected deployments."""

    status: ReleaseDiffFeatureFlagsStatus
    baseline: ReleaseDiffFeatureFlagEvidence
    """The flag configuration version and capture time recorded for a release."""
    target: ReleaseDiffFeatureFlagEvidence
    """The flag configuration version and capture time recorded for a release."""
    changes: list[ReleaseDiffFeatureFlagChange]
    change_count: int
    environment_settings_changed: bool | Unset = UNSET
    truncated: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        status: str = self.status

        baseline = self.baseline.to_dict()

        target = self.target.to_dict()

        changes = []
        for changes_item_data in self.changes:
            changes_item = changes_item_data.to_dict()
            changes.append(changes_item)

        change_count = self.change_count

        environment_settings_changed = self.environment_settings_changed

        truncated = self.truncated

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "status": status,
                "baseline": baseline,
                "target": target,
                "changes": changes,
                "change_count": change_count,
            }
        )
        if environment_settings_changed is not UNSET:
            field_dict["environment_settings_changed"] = environment_settings_changed
        if truncated is not UNSET:
            field_dict["truncated"] = truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_feature_flag_change import ReleaseDiffFeatureFlagChange
        from ..models.release_diff_feature_flag_evidence import ReleaseDiffFeatureFlagEvidence

        d = dict(src_dict)
        status = check_release_diff_feature_flags_status(d.pop("status"))

        baseline = ReleaseDiffFeatureFlagEvidence.from_dict(d.pop("baseline"))

        target = ReleaseDiffFeatureFlagEvidence.from_dict(d.pop("target"))

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = ReleaseDiffFeatureFlagChange.from_dict(changes_item_data)

            changes.append(changes_item)

        change_count = d.pop("change_count")

        environment_settings_changed = d.pop("environment_settings_changed", UNSET)

        truncated = d.pop("truncated", UNSET)

        release_diff_feature_flags = cls(
            status=status,
            baseline=baseline,
            target=target,
            changes=changes,
            change_count=change_count,
            environment_settings_changed=environment_settings_changed,
            truncated=truncated,
        )

        release_diff_feature_flags.additional_properties = d
        return release_diff_feature_flags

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
