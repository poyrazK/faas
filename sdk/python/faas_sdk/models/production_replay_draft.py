from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.production_replay_draft_status import ProductionReplayDraftStatus
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.production_replay import ProductionReplay
    from ..models.production_replay_draft_plan import ProductionReplayDraftPlan
    from ..models.production_replay_release import ProductionReplayRelease


T = TypeVar("T", bound="ProductionReplayDraft")


@_attrs_define
class ProductionReplayDraft:
    """
    Attributes:
        comparison_id (UUID):
        status (ProductionReplayDraftStatus):
        plan (ProductionReplayDraftPlan | Unset):
        pull_request_url (str | Unset):
        preview (str | Unset):
        deployment_id (UUID | Unset): Exact private preview deployment used as the artifact source.
        verification (ProductionReplay | Unset):
        production (ProductionReplayRelease | Unset):
    """

    comparison_id: UUID
    status: ProductionReplayDraftStatus
    plan: ProductionReplayDraftPlan | Unset = UNSET
    pull_request_url: str | Unset = UNSET
    preview: str | Unset = UNSET
    deployment_id: UUID | Unset = UNSET
    verification: ProductionReplay | Unset = UNSET
    production: ProductionReplayRelease | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        comparison_id = str(self.comparison_id)

        status = self.status.value

        plan: dict[str, Any] | Unset = UNSET
        if not isinstance(self.plan, Unset):
            plan = self.plan.to_dict()

        pull_request_url = self.pull_request_url

        preview = self.preview

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        production: dict[str, Any] | Unset = UNSET
        if not isinstance(self.production, Unset):
            production = self.production.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "comparison_id": comparison_id,
                "status": status,
            }
        )
        if plan is not UNSET:
            field_dict["plan"] = plan
        if pull_request_url is not UNSET:
            field_dict["pull_request_url"] = pull_request_url
        if preview is not UNSET:
            field_dict["preview"] = preview
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if verification is not UNSET:
            field_dict["verification"] = verification
        if production is not UNSET:
            field_dict["production"] = production

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.production_replay import ProductionReplay
        from ..models.production_replay_draft_plan import ProductionReplayDraftPlan
        from ..models.production_replay_release import ProductionReplayRelease

        d = dict(src_dict)
        comparison_id = UUID(d.pop("comparison_id"))

        status = ProductionReplayDraftStatus(d.pop("status"))

        _plan = d.pop("plan", UNSET)
        plan: ProductionReplayDraftPlan | Unset
        if isinstance(_plan, Unset):
            plan = UNSET
        else:
            plan = ProductionReplayDraftPlan.from_dict(_plan)

        pull_request_url = d.pop("pull_request_url", UNSET)

        preview = d.pop("preview", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        _verification = d.pop("verification", UNSET)
        verification: ProductionReplay | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = ProductionReplay.from_dict(_verification)

        _production = d.pop("production", UNSET)
        production: ProductionReplayRelease | Unset
        if isinstance(_production, Unset):
            production = UNSET
        else:
            production = ProductionReplayRelease.from_dict(_production)

        production_replay_draft = cls(
            comparison_id=comparison_id,
            status=status,
            plan=plan,
            pull_request_url=pull_request_url,
            preview=preview,
            deployment_id=deployment_id,
            verification=verification,
            production=production,
        )

        production_replay_draft.additional_properties = d
        return production_replay_draft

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
