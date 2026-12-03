from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_baseline_source import ReleaseDiffBaselineSource, check_release_diff_baseline_source
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_project_activation import ReleaseDiffProjectActivation
    from ..models.release_diff_serving_release import ReleaseDiffServingRelease


T = TypeVar("T", bound="ReleaseDiffBaseline")


@_attrs_define
class ReleaseDiffBaseline:
    """How the baseline was chosen. A recorded split can require an explicit baseline selection."""

    source: ReleaseDiffBaselineSource
    recorded_at: datetime.datetime | Unset = UNSET
    serving_before: list[ReleaseDiffServingRelease] | Unset = UNSET
    """ Releases and their weights before the target first received traffic. """
    project_activation: ReleaseDiffProjectActivation | Unset = UNSET
    """ A committed switch of the default project release graph for the target workload. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source: str = self.source

        recorded_at: str | Unset = UNSET
        if not isinstance(self.recorded_at, Unset):
            recorded_at = self.recorded_at.isoformat()

        serving_before: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.serving_before, Unset):
            serving_before = []
            for serving_before_item_data in self.serving_before:
                serving_before_item = serving_before_item_data.to_dict()
                serving_before.append(serving_before_item)

        project_activation: dict[str, Any] | Unset = UNSET
        if not isinstance(self.project_activation, Unset):
            project_activation = self.project_activation.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
            }
        )
        if recorded_at is not UNSET:
            field_dict["recorded_at"] = recorded_at
        if serving_before is not UNSET:
            field_dict["serving_before"] = serving_before
        if project_activation is not UNSET:
            field_dict["project_activation"] = project_activation

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_project_activation import ReleaseDiffProjectActivation
        from ..models.release_diff_serving_release import ReleaseDiffServingRelease

        d = dict(src_dict)
        source = check_release_diff_baseline_source(d.pop("source"))

        _recorded_at = d.pop("recorded_at", UNSET)
        recorded_at: datetime.datetime | Unset
        if isinstance(_recorded_at, Unset):
            recorded_at = UNSET
        else:
            recorded_at = datetime.datetime.fromisoformat(_recorded_at)

        _serving_before = d.pop("serving_before", UNSET)
        serving_before: list[ReleaseDiffServingRelease] | Unset = UNSET
        if _serving_before is not UNSET:
            serving_before = []
            for serving_before_item_data in _serving_before:
                serving_before_item = ReleaseDiffServingRelease.from_dict(serving_before_item_data)

                serving_before.append(serving_before_item)

        _project_activation = d.pop("project_activation", UNSET)
        project_activation: ReleaseDiffProjectActivation | Unset
        if isinstance(_project_activation, Unset):
            project_activation = UNSET
        else:
            project_activation = ReleaseDiffProjectActivation.from_dict(_project_activation)

        release_diff_baseline = cls(
            source=source,
            recorded_at=recorded_at,
            serving_before=serving_before,
            project_activation=project_activation,
        )

        release_diff_baseline.additional_properties = d
        return release_diff_baseline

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
