from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.postgres_promotion_timeline_binding_group import PostgresPromotionTimelineBindingGroup


T = TypeVar("T", bound="PostgresPromotionTimelineBindingBreakdown")


@_attrs_define
class PostgresPromotionTimelineBindingBreakdown:
    """Recorded query errors grouped by binding for a promotion comparison."""

    groups: list[PostgresPromotionTimelineBindingGroup]
    """Binding groups and the unattributed group whose retained counts sum to the corresponding database-wide
    totals."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        groups = []
        for groups_item_data in self.groups:
            groups_item = groups_item_data.to_dict()
            groups.append(groups_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "groups": groups,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_timeline_binding_group import PostgresPromotionTimelineBindingGroup

        d = dict(src_dict)
        groups = []
        _groups = d.pop("groups")
        for groups_item_data in _groups:
            groups_item = PostgresPromotionTimelineBindingGroup.from_dict(groups_item_data)

            groups.append(groups_item)

        postgres_promotion_timeline_binding_breakdown = cls(
            groups=groups,
        )

        postgres_promotion_timeline_binding_breakdown.additional_properties = d
        return postgres_promotion_timeline_binding_breakdown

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
