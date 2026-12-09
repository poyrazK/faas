from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.staged_preview_promotion_rollout import (
    StagedPreviewPromotionRollout,
    check_staged_preview_promotion_rollout,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="StagedPreviewPromotion")


@_attrs_define
class StagedPreviewPromotion:
    """Preview comparison evidence that a staged promotion must match."""

    comparison_url: str
    check_id: str
    """Passing staged route check from the saved comparison."""
    path: str
    """Confirm the original app-relative GET path without a query."""
    rollout: StagedPreviewPromotionRollout | Unset = UNSET
    """Start the existing balanced rollout at 1% traffic."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        comparison_url = self.comparison_url

        check_id = self.check_id

        path = self.path

        rollout: str | Unset = UNSET
        if not isinstance(self.rollout, Unset):
            rollout = self.rollout

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "comparison_url": comparison_url,
                "check_id": check_id,
                "path": path,
            }
        )
        if rollout is not UNSET:
            field_dict["rollout"] = rollout

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        comparison_url = d.pop("comparison_url")

        check_id = d.pop("check_id")

        path = d.pop("path")

        _rollout = d.pop("rollout", UNSET)
        rollout: StagedPreviewPromotionRollout | Unset
        if isinstance(_rollout, Unset):
            rollout = UNSET
        else:
            rollout = check_staged_preview_promotion_rollout(_rollout)

        staged_preview_promotion = cls(
            comparison_url=comparison_url,
            check_id=check_id,
            path=path,
            rollout=rollout,
        )

        staged_preview_promotion.additional_properties = d
        return staged_preview_promotion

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
