from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_handler_delivery_evidence_stage import (
    ReleaseEventHandlerDeliveryEvidenceStage,
    check_release_event_handler_delivery_evidence_stage,
)
from ..models.release_event_handler_delivery_evidence_status import (
    ReleaseEventHandlerDeliveryEvidenceStatus,
    check_release_event_handler_delivery_evidence_status,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventHandlerDeliveryEvidence")


@_attrs_define
class ReleaseEventHandlerDeliveryEvidence:
    """Delivery evidence collected for the subscriber in a handler-hop fixture."""

    stage: ReleaseEventHandlerDeliveryEvidenceStage
    status: ReleaseEventHandlerDeliveryEvidenceStatus
    attempts: int
    acknowledged: bool
    invocation_id: UUID | Unset = UNSET
    subscription_sha256: str | Unset = UNSET
    code: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        stage: str = self.stage

        status: str = self.status

        attempts = self.attempts

        acknowledged = self.acknowledged

        invocation_id: str | Unset = UNSET
        if not isinstance(self.invocation_id, Unset):
            invocation_id = str(self.invocation_id)

        subscription_sha256 = self.subscription_sha256

        code = self.code

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "stage": stage,
                "status": status,
                "attempts": attempts,
                "acknowledged": acknowledged,
            }
        )
        if invocation_id is not UNSET:
            field_dict["invocation_id"] = invocation_id
        if subscription_sha256 is not UNSET:
            field_dict["subscription_sha256"] = subscription_sha256
        if code is not UNSET:
            field_dict["code"] = code

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        stage = check_release_event_handler_delivery_evidence_stage(d.pop("stage"))

        status = check_release_event_handler_delivery_evidence_status(d.pop("status"))

        attempts = d.pop("attempts")

        acknowledged = d.pop("acknowledged")

        _invocation_id = d.pop("invocation_id", UNSET)
        invocation_id: UUID | Unset
        if isinstance(_invocation_id, Unset):
            invocation_id = UNSET
        else:
            invocation_id = UUID(_invocation_id)

        subscription_sha256 = d.pop("subscription_sha256", UNSET)

        code = d.pop("code", UNSET)

        release_event_handler_delivery_evidence = cls(
            stage=stage,
            status=status,
            attempts=attempts,
            acknowledged=acknowledged,
            invocation_id=invocation_id,
            subscription_sha256=subscription_sha256,
            code=code,
        )

        release_event_handler_delivery_evidence.additional_properties = d
        return release_event_handler_delivery_evidence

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
