from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.production_repair_verification_target_rollout import (
    ProductionRepairVerificationTargetRollout,
    check_production_repair_verification_target_rollout,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ProductionRepairVerificationTarget")


@_attrs_define(init=False)
class ProductionRepairVerificationTarget:
    """Check the original GET against the promoted merge of the exact repair PR. Supply one of from_promotion,
    from_incident, or from_comparison.

    """

    pr_number: int
    fix_commit_sha: str
    from_promotion: str | Unset = UNSET
    from_incident: str | Unset = UNSET
    from_comparison: UUID | Unset = UNSET
    rollout: ProductionRepairVerificationTargetRollout | Unset = UNSET
    """Start the comparison repair at 1 percent and require its original GET before advancing."""
    preview_deployment_id: UUID | Unset = UNSET
    """Required for a comparison repair or a queued failed-promotion repair."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def __init__(
        self,
        from_promotion: str | Unset = UNSET,
        pr_number: int | Unset = UNSET,
        fix_commit_sha: str | Unset = UNSET,
        *,
        from_incident: str | Unset = UNSET,
        from_comparison: UUID | Unset = UNSET,
        rollout: ProductionRepairVerificationTargetRollout | Unset = UNSET,
        preview_deployment_id: UUID | Unset = UNSET,
    ) -> None:
        if isinstance(pr_number, Unset) or isinstance(fix_commit_sha, Unset):
            raise TypeError("pr_number and fix_commit_sha are required")
        self.__attrs_init__(
            pr_number=pr_number,
            fix_commit_sha=fix_commit_sha,
            from_promotion=from_promotion,
            from_incident=from_incident,
            from_comparison=from_comparison,
            rollout=rollout,
            preview_deployment_id=preview_deployment_id,
        )

    def to_dict(self) -> dict[str, Any]:
        pr_number = self.pr_number

        fix_commit_sha = self.fix_commit_sha

        from_promotion = self.from_promotion

        from_incident = self.from_incident

        from_comparison: str | Unset = UNSET
        if not isinstance(self.from_comparison, Unset):
            from_comparison = str(self.from_comparison)

        rollout: str | Unset = UNSET
        if not isinstance(self.rollout, Unset):
            rollout = self.rollout

        preview_deployment_id: str | Unset = UNSET
        if not isinstance(self.preview_deployment_id, Unset):
            preview_deployment_id = str(self.preview_deployment_id)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "pr_number": pr_number,
                "fix_commit_sha": fix_commit_sha,
            }
        )
        if from_promotion is not UNSET:
            field_dict["from_promotion"] = from_promotion
        if from_incident is not UNSET:
            field_dict["from_incident"] = from_incident
        if from_comparison is not UNSET:
            field_dict["from_comparison"] = from_comparison
        if rollout is not UNSET:
            field_dict["rollout"] = rollout
        if preview_deployment_id is not UNSET:
            field_dict["preview_deployment_id"] = preview_deployment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        pr_number = d.pop("pr_number")

        fix_commit_sha = d.pop("fix_commit_sha")

        from_promotion = d.pop("from_promotion", UNSET)

        from_incident = d.pop("from_incident", UNSET)

        _from_comparison = d.pop("from_comparison", UNSET)
        from_comparison: UUID | Unset
        if isinstance(_from_comparison, Unset):
            from_comparison = UNSET
        else:
            from_comparison = UUID(_from_comparison)

        _rollout = d.pop("rollout", UNSET)
        rollout: ProductionRepairVerificationTargetRollout | Unset
        if isinstance(_rollout, Unset):
            rollout = UNSET
        else:
            rollout = check_production_repair_verification_target_rollout(_rollout)

        _preview_deployment_id = d.pop("preview_deployment_id", UNSET)
        preview_deployment_id: UUID | Unset
        if isinstance(_preview_deployment_id, Unset):
            preview_deployment_id = UNSET
        else:
            preview_deployment_id = UUID(_preview_deployment_id)

        production_repair_verification_target = cls(
            pr_number=pr_number,
            fix_commit_sha=fix_commit_sha,
            from_promotion=from_promotion,
            from_incident=from_incident,
            from_comparison=from_comparison,
            rollout=rollout,
            preview_deployment_id=preview_deployment_id,
        )

        production_repair_verification_target.additional_properties = d
        return production_repair_verification_target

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
