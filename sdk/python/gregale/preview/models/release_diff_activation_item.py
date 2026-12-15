from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_activation_item_baseline_status import (
    ReleaseDiffActivationItemBaselineStatus,
    check_release_diff_activation_item_baseline_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_activation_side import ReleaseDiffActivationSide
    from ..models.release_diff_project_activation import ReleaseDiffProjectActivation
    from ..models.release_diff_serving_release import ReleaseDiffServingRelease


T = TypeVar("T", bound="ReleaseDiffActivationItem")


@_attrs_define
class ReleaseDiffActivationItem:
    """A deployment serving event with its recorded baseline and previous serving release."""

    activation: ReleaseDiffProjectActivation
    """A committed switch of the default project release graph for the target workload."""
    recorded_at: datetime.datetime
    baseline_status: ReleaseDiffActivationItemBaselineStatus
    reactivation: bool
    """The deployment had served before based on recorded routing evidence."""
    baseline: ReleaseDiffActivationSide | Unset = UNSET
    """The deployment identifier and revision for one side of a serving event."""
    baseline_retained: bool | Unset = UNSET
    """A partial comparison can be reopened using retained baseline evidence."""
    serving_before: list[ReleaseDiffServingRelease] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        activation = self.activation.to_dict()

        recorded_at = self.recorded_at.isoformat()

        baseline_status: str = self.baseline_status

        reactivation = self.reactivation

        baseline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.baseline, Unset):
            baseline = self.baseline.to_dict()

        baseline_retained = self.baseline_retained

        serving_before: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.serving_before, Unset):
            serving_before = []
            for serving_before_item_data in self.serving_before:
                serving_before_item = serving_before_item_data.to_dict()
                serving_before.append(serving_before_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "activation": activation,
                "recorded_at": recorded_at,
                "baseline_status": baseline_status,
                "reactivation": reactivation,
            }
        )
        if baseline is not UNSET:
            field_dict["baseline"] = baseline
        if baseline_retained is not UNSET:
            field_dict["baseline_retained"] = baseline_retained
        if serving_before is not UNSET:
            field_dict["serving_before"] = serving_before

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_activation_side import ReleaseDiffActivationSide
        from ..models.release_diff_project_activation import ReleaseDiffProjectActivation
        from ..models.release_diff_serving_release import ReleaseDiffServingRelease

        d = dict(src_dict)
        activation = ReleaseDiffProjectActivation.from_dict(d.pop("activation"))

        recorded_at = datetime.datetime.fromisoformat(d.pop("recorded_at"))

        baseline_status = check_release_diff_activation_item_baseline_status(d.pop("baseline_status"))

        reactivation = d.pop("reactivation")

        _baseline = d.pop("baseline", UNSET)
        baseline: ReleaseDiffActivationSide | Unset
        if isinstance(_baseline, Unset):
            baseline = UNSET
        else:
            baseline = ReleaseDiffActivationSide.from_dict(_baseline)

        baseline_retained = d.pop("baseline_retained", UNSET)

        _serving_before = d.pop("serving_before", UNSET)
        serving_before: list[ReleaseDiffServingRelease] | Unset = UNSET
        if _serving_before is not UNSET:
            serving_before = []
            for serving_before_item_data in _serving_before:
                serving_before_item = ReleaseDiffServingRelease.from_dict(serving_before_item_data)

                serving_before.append(serving_before_item)

        release_diff_activation_item = cls(
            activation=activation,
            recorded_at=recorded_at,
            baseline_status=baseline_status,
            reactivation=reactivation,
            baseline=baseline,
            baseline_retained=baseline_retained,
            serving_before=serving_before,
        )

        release_diff_activation_item.additional_properties = d
        return release_diff_activation_item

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
