from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.rollout_investigation_ready_webhook_payload_status import (
    RolloutInvestigationReadyWebhookPayloadStatus,
    check_rollout_investigation_ready_webhook_payload_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.rollout_investigation_ready_webhook_payload_repair_lookup import (
        RolloutInvestigationReadyWebhookPayloadRepairLookup,
    )
    from ..models.rollout_investigation_ready_webhook_payload_restoration import (
        RolloutInvestigationReadyWebhookPayloadRestoration,
    )


T = TypeVar("T", bound="RolloutInvestigationReadyWebhookPayload")


@_attrs_define
class RolloutInvestigationReadyWebhookPayload:
    """A saved-preview canary investigation finished collecting evidence."""

    event_id: UUID
    """ Stable investigation event ID shared by retries and recipients. """
    investigation_id: UUID
    app_id: UUID
    app: str
    status: RolloutInvestigationReadyWebhookPayloadStatus
    promotion_attempt_id: str
    deployment_id: UUID
    predecessor_deployment_id: UUID
    candidate_http_status: int
    completed_at: datetime.datetime
    history_path: str
    """ Signed-in rollout history path for this attempt. """
    restoration: RolloutInvestigationReadyWebhookPayloadRestoration | Unset = UNSET
    repair_lookup: RolloutInvestigationReadyWebhookPayloadRepairLookup | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_id = str(self.event_id)

        investigation_id = str(self.investigation_id)

        app_id = str(self.app_id)

        app = self.app

        status: str = self.status

        promotion_attempt_id = self.promotion_attempt_id

        deployment_id = str(self.deployment_id)

        predecessor_deployment_id = str(self.predecessor_deployment_id)

        candidate_http_status = self.candidate_http_status

        completed_at = self.completed_at.isoformat()

        history_path = self.history_path

        restoration: dict[str, Any] | Unset = UNSET
        if not isinstance(self.restoration, Unset):
            restoration = self.restoration.to_dict()

        repair_lookup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.repair_lookup, Unset):
            repair_lookup = self.repair_lookup.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_id": event_id,
                "investigation_id": investigation_id,
                "app_id": app_id,
                "app": app,
                "status": status,
                "promotion_attempt_id": promotion_attempt_id,
                "deployment_id": deployment_id,
                "predecessor_deployment_id": predecessor_deployment_id,
                "candidate_http_status": candidate_http_status,
                "completed_at": completed_at,
                "history_path": history_path,
            }
        )
        if restoration is not UNSET:
            field_dict["restoration"] = restoration
        if repair_lookup is not UNSET:
            field_dict["repair_lookup"] = repair_lookup

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.rollout_investigation_ready_webhook_payload_repair_lookup import (
            RolloutInvestigationReadyWebhookPayloadRepairLookup,
        )
        from ..models.rollout_investigation_ready_webhook_payload_restoration import (
            RolloutInvestigationReadyWebhookPayloadRestoration,
        )

        d = dict(src_dict)
        event_id = UUID(d.pop("event_id"))

        investigation_id = UUID(d.pop("investigation_id"))

        app_id = UUID(d.pop("app_id"))

        app = d.pop("app")

        status = check_rollout_investigation_ready_webhook_payload_status(
            d.pop("status")
        )

        promotion_attempt_id = d.pop("promotion_attempt_id")

        deployment_id = UUID(d.pop("deployment_id"))

        predecessor_deployment_id = UUID(d.pop("predecessor_deployment_id"))

        candidate_http_status = d.pop("candidate_http_status")

        completed_at = datetime.datetime.fromisoformat(d.pop("completed_at"))

        history_path = d.pop("history_path")

        _restoration = d.pop("restoration", UNSET)
        restoration: RolloutInvestigationReadyWebhookPayloadRestoration | Unset
        if isinstance(_restoration, Unset):
            restoration = UNSET
        else:
            restoration = RolloutInvestigationReadyWebhookPayloadRestoration.from_dict(
                _restoration
            )

        _repair_lookup = d.pop("repair_lookup", UNSET)
        repair_lookup: RolloutInvestigationReadyWebhookPayloadRepairLookup | Unset
        if isinstance(_repair_lookup, Unset):
            repair_lookup = UNSET
        else:
            repair_lookup = (
                RolloutInvestigationReadyWebhookPayloadRepairLookup.from_dict(
                    _repair_lookup
                )
            )

        rollout_investigation_ready_webhook_payload = cls(
            event_id=event_id,
            investigation_id=investigation_id,
            app_id=app_id,
            app=app,
            status=status,
            promotion_attempt_id=promotion_attempt_id,
            deployment_id=deployment_id,
            predecessor_deployment_id=predecessor_deployment_id,
            candidate_http_status=candidate_http_status,
            completed_at=completed_at,
            history_path=history_path,
            restoration=restoration,
            repair_lookup=repair_lookup,
        )

        rollout_investigation_ready_webhook_payload.additional_properties = d
        return rollout_investigation_ready_webhook_payload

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
