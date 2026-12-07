from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.comparison_repair_rollout import ComparisonRepairRollout
    from ..models.promotion_serving_verification import PromotionServingVerification


T = TypeVar("T", bound="ReleaseComparisonEvidence")


@_attrs_define
class ReleaseComparisonEvidence:
    """Exact release and GET evidence for a comparison repair."""

    comparison_id: UUID
    path: str
    status: str
    message: str
    rollout: ComparisonRepairRollout | Unset = UNSET
    verification: PromotionServingVerification | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        comparison_id = str(self.comparison_id)

        path = self.path

        status = self.status

        message = self.message

        rollout: dict[str, Any] | Unset = UNSET
        if not isinstance(self.rollout, Unset):
            rollout = self.rollout.to_dict()

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "comparison_id": comparison_id,
                "path": path,
                "status": status,
                "message": message,
            }
        )
        if rollout is not UNSET:
            field_dict["rollout"] = rollout
        if verification is not UNSET:
            field_dict["verification"] = verification

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.comparison_repair_rollout import ComparisonRepairRollout
        from ..models.promotion_serving_verification import PromotionServingVerification

        d = dict(src_dict)
        comparison_id = UUID(d.pop("comparison_id"))

        path = d.pop("path")

        status = d.pop("status")

        message = d.pop("message")

        _rollout = d.pop("rollout", UNSET)
        rollout: ComparisonRepairRollout | Unset
        if isinstance(_rollout, Unset):
            rollout = UNSET
        else:
            rollout = ComparisonRepairRollout.from_dict(_rollout)

        _verification = d.pop("verification", UNSET)
        verification: PromotionServingVerification | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = PromotionServingVerification.from_dict(_verification)

        release_comparison_evidence = cls(
            comparison_id=comparison_id,
            path=path,
            status=status,
            message=message,
            rollout=rollout,
            verification=verification,
        )

        release_comparison_evidence.additional_properties = d
        return release_comparison_evidence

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
