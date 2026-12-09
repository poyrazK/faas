from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.staged_preview_route import StagedPreviewRoute


T = TypeVar("T", bound="DeploymentStageStateStagedPreviewRouteChecksAdditionalProperty")


@_attrs_define
class DeploymentStageStateStagedPreviewRouteChecksAdditionalProperty:
    attempt_id: str
    result: StagedPreviewRoute
    """A saved preview comparison and its zero-traffic production candidate."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        attempt_id = self.attempt_id

        result = self.result.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "attempt_id": attempt_id,
                "result": result,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.staged_preview_route import StagedPreviewRoute

        d = dict(src_dict)
        attempt_id = d.pop("attempt_id")

        result = StagedPreviewRoute.from_dict(d.pop("result"))

        deployment_stage_state_staged_preview_route_checks_additional_property = cls(
            attempt_id=attempt_id,
            result=result,
        )

        deployment_stage_state_staged_preview_route_checks_additional_property.additional_properties = d
        return deployment_stage_state_staged_preview_route_checks_additional_property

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
