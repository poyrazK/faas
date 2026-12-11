from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.comparison_repair_rollout import ComparisonRepairRollout
    from ..models.promotion_serving_verification import PromotionServingVerification
    from ..models.release_traffic_snapshot import ReleaseTrafficSnapshot


T = TypeVar("T", bound="SavedPreviewRollout")


@_attrs_define
class SavedPreviewRollout:
    """A production rollout linked to an existing preview route comparison."""

    path: str
    status: str
    rollout: ComparisonRepairRollout
    """Guarded production rollout progress for an approved comparison repair."""
    current_traffic: ReleaseTrafficSnapshot | Unset = UNSET
    """The observed production traffic weights for the releases in scope."""
    verification: PromotionServingVerification | Unset = UNSET
    """The observed production response and its serving deployment after promotion."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        status = self.status

        rollout = self.rollout.to_dict()

        current_traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.current_traffic, Unset):
            current_traffic = self.current_traffic.to_dict()

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "status": status,
                "rollout": rollout,
            }
        )
        if current_traffic is not UNSET:
            field_dict["current_traffic"] = current_traffic
        if verification is not UNSET:
            field_dict["verification"] = verification

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.comparison_repair_rollout import ComparisonRepairRollout
        from ..models.promotion_serving_verification import PromotionServingVerification
        from ..models.release_traffic_snapshot import ReleaseTrafficSnapshot

        d = dict(src_dict)
        path = d.pop("path")

        status = d.pop("status")

        rollout = ComparisonRepairRollout.from_dict(d.pop("rollout"))

        _current_traffic = d.pop("current_traffic", UNSET)
        current_traffic: ReleaseTrafficSnapshot | Unset
        if isinstance(_current_traffic, Unset):
            current_traffic = UNSET
        else:
            current_traffic = ReleaseTrafficSnapshot.from_dict(_current_traffic)

        _verification = d.pop("verification", UNSET)
        verification: PromotionServingVerification | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = PromotionServingVerification.from_dict(_verification)

        saved_preview_rollout = cls(
            path=path,
            status=status,
            rollout=rollout,
            current_traffic=current_traffic,
            verification=verification,
        )

        saved_preview_rollout.additional_properties = d
        return saved_preview_rollout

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
