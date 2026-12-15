from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_route_policy_status import (
    ReleaseDiffRoutePolicyStatus,
    check_release_diff_route_policy_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_route_policy_change import ReleaseDiffRoutePolicyChange
    from ..models.release_diff_route_policy_evidence import ReleaseDiffRoutePolicyEvidence


T = TypeVar("T", bound="ReleaseDiffRoutePolicy")


@_attrs_define
class ReleaseDiffRoutePolicy:
    """A redacted comparison of the app-owned gateway rules captured for the selected deployments."""

    status: ReleaseDiffRoutePolicyStatus
    baseline: ReleaseDiffRoutePolicyEvidence
    """The time gateway route policy evidence was captured for the deployment."""
    target: ReleaseDiffRoutePolicyEvidence
    """The time gateway route policy evidence was captured for the deployment."""
    changes: list[ReleaseDiffRoutePolicyChange]
    change_count: int
    """Total changed rules including omitted entries."""
    unknown_count: int
    """Rules whose settings could only be partially compared."""
    truncated: bool | Unset = UNSET
    """Only the first 100 rule changes are included."""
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

        unknown_count = self.unknown_count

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
                "unknown_count": unknown_count,
            }
        )
        if truncated is not UNSET:
            field_dict["truncated"] = truncated

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_route_policy_change import ReleaseDiffRoutePolicyChange
        from ..models.release_diff_route_policy_evidence import ReleaseDiffRoutePolicyEvidence

        d = dict(src_dict)
        status = check_release_diff_route_policy_status(d.pop("status"))

        baseline = ReleaseDiffRoutePolicyEvidence.from_dict(d.pop("baseline"))

        target = ReleaseDiffRoutePolicyEvidence.from_dict(d.pop("target"))

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = ReleaseDiffRoutePolicyChange.from_dict(changes_item_data)

            changes.append(changes_item)

        change_count = d.pop("change_count")

        unknown_count = d.pop("unknown_count")

        truncated = d.pop("truncated", UNSET)

        release_diff_route_policy = cls(
            status=status,
            baseline=baseline,
            target=target,
            changes=changes,
            change_count=change_count,
            unknown_count=unknown_count,
            truncated=truncated,
        )

        release_diff_route_policy.additional_properties = d
        return release_diff_route_policy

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
