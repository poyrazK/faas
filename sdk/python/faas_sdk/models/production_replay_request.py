from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.production_replay_request_fixture import ProductionReplayRequestFixture


T = TypeVar("T", bound="ProductionReplayRequest")


@_attrs_define
class ProductionReplayRequest:
    """Select a recorded production request to replay on an exact release."""

    deployment_id: UUID
    fixture: ProductionReplayRequestFixture
    """Synthetic JSON fixture for the isolated runtime."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        fixture = self.fixture.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "fixture": fixture,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_replay_request_fixture import ProductionReplayRequestFixture

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        fixture = ProductionReplayRequestFixture.from_dict(d.pop("fixture"))

        production_replay_request = cls(
            deployment_id=deployment_id,
            fixture=fixture,
        )

        production_replay_request.additional_properties = d
        return production_replay_request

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
