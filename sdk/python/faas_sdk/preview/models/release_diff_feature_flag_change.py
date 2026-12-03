from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_feature_flag_change_change import (
    ReleaseDiffFeatureFlagChangeChange,
    check_release_diff_feature_flag_change_change,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_feature_flag import ReleaseDiffFeatureFlag
    from ..models.release_diff_flag_rollout import ReleaseDiffFlagRollout


T = TypeVar("T", bound="ReleaseDiffFeatureFlagChange")


@_attrs_define
class ReleaseDiffFeatureFlagChange:
    """An observed change to one feature flag, including any changed rollout rules."""

    key: str
    change: ReleaseDiffFeatureFlagChangeChange
    changed_fields: list[str] | Unset = UNSET
    before: ReleaseDiffFeatureFlag | Unset = UNSET
    """A recorded feature flag type, enabled state, kill switch, and Boolean default."""
    after: ReleaseDiffFeatureFlag | Unset = UNSET
    """A recorded feature flag type, enabled state, kill switch, and Boolean default."""
    rollouts: list[ReleaseDiffFlagRollout] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        change: str = self.change

        changed_fields: list[str] | Unset = UNSET
        if not isinstance(self.changed_fields, Unset):
            changed_fields = self.changed_fields

        before: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before, Unset):
            before = self.before.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        rollouts: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.rollouts, Unset):
            rollouts = []
            for rollouts_item_data in self.rollouts:
                rollouts_item = rollouts_item_data.to_dict()
                rollouts.append(rollouts_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "change": change,
            }
        )
        if changed_fields is not UNSET:
            field_dict["changed_fields"] = changed_fields
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after
        if rollouts is not UNSET:
            field_dict["rollouts"] = rollouts

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_feature_flag import ReleaseDiffFeatureFlag
        from ..models.release_diff_flag_rollout import ReleaseDiffFlagRollout

        d = dict(src_dict)
        key = d.pop("key")

        change = check_release_diff_feature_flag_change_change(d.pop("change"))

        changed_fields = cast(list[str], d.pop("changed_fields", UNSET))

        _before = d.pop("before", UNSET)
        before: ReleaseDiffFeatureFlag | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = ReleaseDiffFeatureFlag.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: ReleaseDiffFeatureFlag | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = ReleaseDiffFeatureFlag.from_dict(_after)

        _rollouts = d.pop("rollouts", UNSET)
        rollouts: list[ReleaseDiffFlagRollout] | Unset = UNSET
        if _rollouts is not UNSET:
            rollouts = []
            for rollouts_item_data in _rollouts:
                rollouts_item = ReleaseDiffFlagRollout.from_dict(rollouts_item_data)

                rollouts.append(rollouts_item)

        release_diff_feature_flag_change = cls(
            key=key,
            change=change,
            changed_fields=changed_fields,
            before=before,
            after=after,
            rollouts=rollouts,
        )

        release_diff_feature_flag_change.additional_properties = d
        return release_diff_feature_flag_change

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
