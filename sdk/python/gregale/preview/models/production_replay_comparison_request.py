from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.production_replay_comparison_request_fixture import ProductionReplayComparisonRequestFixture


T = TypeVar("T", bound="ProductionReplayComparisonRequest")


@_attrs_define
class ProductionReplayComparisonRequest:
    """Select the production request and releases to replay and compare."""

    baseline_deployment_id: UUID
    """Last passing deployment for the recorded GET."""
    deployment_id: UUID
    """Retained deployment with the missing or changed production check."""
    fixture: ProductionReplayComparisonRequestFixture
    """Common synthetic JSON fixture for both isolated runtimes."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        baseline_deployment_id = str(self.baseline_deployment_id)

        deployment_id = str(self.deployment_id)

        fixture = self.fixture.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "baseline_deployment_id": baseline_deployment_id,
                "deployment_id": deployment_id,
                "fixture": fixture,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_replay_comparison_request_fixture import ProductionReplayComparisonRequestFixture

        d = dict(src_dict)
        baseline_deployment_id = UUID(d.pop("baseline_deployment_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        fixture = ProductionReplayComparisonRequestFixture.from_dict(d.pop("fixture"))

        production_replay_comparison_request = cls(
            baseline_deployment_id=baseline_deployment_id,
            deployment_id=deployment_id,
            fixture=fixture,
        )

        production_replay_comparison_request.additional_properties = d
        return production_replay_comparison_request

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
