from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.deployment_serving_release import DeploymentServingRelease


T = TypeVar("T", bound="DeploymentFailureEvidence")


@_attrs_define
class DeploymentFailureEvidence:
    """Recorded stage and an observation of live traffic in the failed deployment's environment."""

    stage: str | Unset = UNSET
    """Last recorded failed stage. Omitted for failures without recorded stage history."""
    serving_releases: list[DeploymentServingRelease] | Unset = UNSET
    """Releases receiving traffic at the time of the read. An empty array means none. Omitted when traffic could
    not be read."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        stage = self.stage

        serving_releases: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.serving_releases, Unset):
            serving_releases = []
            for serving_releases_item_data in self.serving_releases:
                serving_releases_item = serving_releases_item_data.to_dict()
                serving_releases.append(serving_releases_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if stage is not UNSET:
            field_dict["stage"] = stage
        if serving_releases is not UNSET:
            field_dict["serving_releases"] = serving_releases

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.deployment_serving_release import DeploymentServingRelease

        d = dict(src_dict)
        stage = d.pop("stage", UNSET)

        _serving_releases = d.pop("serving_releases", UNSET)
        serving_releases: list[DeploymentServingRelease] | Unset = UNSET
        if _serving_releases is not UNSET:
            serving_releases = []
            for serving_releases_item_data in _serving_releases:
                serving_releases_item = DeploymentServingRelease.from_dict(serving_releases_item_data)

                serving_releases.append(serving_releases_item)

        deployment_failure_evidence = cls(
            stage=stage,
            serving_releases=serving_releases,
        )

        deployment_failure_evidence.additional_properties = d
        return deployment_failure_evidence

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
