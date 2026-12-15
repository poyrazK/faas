from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.rollout_outcome_webhook_payload_status import (
    RolloutOutcomeWebhookPayloadStatus,
    check_rollout_outcome_webhook_payload_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.rollout_outcome_webhook_payload_verification import RolloutOutcomeWebhookPayloadVerification


T = TypeVar("T", bound="RolloutOutcomeWebhookPayload")


@_attrs_define
class RolloutOutcomeWebhookPayload:
    """Recorded comparison rollout outcome with the exact production GET when available."""

    event_id: UUID
    """Stable outcome ID shared by retries and recipients."""
    app_id: UUID
    app: str
    status: RolloutOutcomeWebhookPayloadStatus
    promotion_attempt_id: str
    deployment_id: UUID
    predecessor_deployment_id: UUID
    comparison_id: UUID
    finished_at: datetime.datetime
    path: str
    history_path: str
    """Authenticated rollout history path associated with the delivered outcome."""
    verification: RolloutOutcomeWebhookPayloadVerification | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_id = str(self.event_id)

        app_id = str(self.app_id)

        app = self.app

        status: str = self.status

        promotion_attempt_id = self.promotion_attempt_id

        deployment_id = str(self.deployment_id)

        predecessor_deployment_id = str(self.predecessor_deployment_id)

        comparison_id = str(self.comparison_id)

        finished_at = self.finished_at.isoformat()

        path = self.path

        history_path = self.history_path

        verification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.verification, Unset):
            verification = self.verification.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_id": event_id,
                "app_id": app_id,
                "app": app,
                "status": status,
                "promotion_attempt_id": promotion_attempt_id,
                "deployment_id": deployment_id,
                "predecessor_deployment_id": predecessor_deployment_id,
                "comparison_id": comparison_id,
                "finished_at": finished_at,
                "path": path,
                "history_path": history_path,
            }
        )
        if verification is not UNSET:
            field_dict["verification"] = verification

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.rollout_outcome_webhook_payload_verification import RolloutOutcomeWebhookPayloadVerification

        d = dict(src_dict)
        event_id = UUID(d.pop("event_id"))

        app_id = UUID(d.pop("app_id"))

        app = d.pop("app")

        status = check_rollout_outcome_webhook_payload_status(d.pop("status"))

        promotion_attempt_id = d.pop("promotion_attempt_id")

        deployment_id = UUID(d.pop("deployment_id"))

        predecessor_deployment_id = UUID(d.pop("predecessor_deployment_id"))

        comparison_id = UUID(d.pop("comparison_id"))

        finished_at = datetime.datetime.fromisoformat(d.pop("finished_at"))

        path = d.pop("path")

        history_path = d.pop("history_path")

        _verification = d.pop("verification", UNSET)
        verification: RolloutOutcomeWebhookPayloadVerification | Unset
        if isinstance(_verification, Unset):
            verification = UNSET
        else:
            verification = RolloutOutcomeWebhookPayloadVerification.from_dict(_verification)

        rollout_outcome_webhook_payload = cls(
            event_id=event_id,
            app_id=app_id,
            app=app,
            status=status,
            promotion_attempt_id=promotion_attempt_id,
            deployment_id=deployment_id,
            predecessor_deployment_id=predecessor_deployment_id,
            comparison_id=comparison_id,
            finished_at=finished_at,
            path=path,
            history_path=history_path,
            verification=verification,
        )

        rollout_outcome_webhook_payload.additional_properties = d
        return rollout_outcome_webhook_payload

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
