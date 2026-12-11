from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_handler_result_status import (
    ReleaseEventHandlerResultStatus,
    check_release_event_handler_result_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_handler_delivery_evidence import ReleaseEventHandlerDeliveryEvidence
    from ..models.release_event_handler_event_evidence import ReleaseEventHandlerEventEvidence


T = TypeVar("T", bound="ReleaseEventHandlerResult")


@_attrs_define
class ReleaseEventHandlerResult:
    """Execution and acknowledgement results for a declared handler-check fixture."""

    name: str
    status: ReleaseEventHandlerResultStatus
    attempts: int
    acknowledged: bool
    code: str | Unset = UNSET
    event_assertion: ReleaseEventHandlerEventEvidence | Unset = UNSET
    """Identity and routing evidence for an event observed during a handler check."""
    delivery: ReleaseEventHandlerDeliveryEvidence | Unset = UNSET
    """Delivery evidence collected for the subscriber in a handler-hop fixture."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        status: str = self.status

        attempts = self.attempts

        acknowledged = self.acknowledged

        code = self.code

        event_assertion: dict[str, Any] | Unset = UNSET
        if not isinstance(self.event_assertion, Unset):
            event_assertion = self.event_assertion.to_dict()

        delivery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.delivery, Unset):
            delivery = self.delivery.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "name": name,
                "status": status,
                "attempts": attempts,
                "acknowledged": acknowledged,
            }
        )
        if code is not UNSET:
            field_dict["code"] = code
        if event_assertion is not UNSET:
            field_dict["event_assertion"] = event_assertion
        if delivery is not UNSET:
            field_dict["delivery"] = delivery

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_handler_delivery_evidence import ReleaseEventHandlerDeliveryEvidence
        from ..models.release_event_handler_event_evidence import ReleaseEventHandlerEventEvidence

        d = dict(src_dict)
        name = d.pop("name")

        status = check_release_event_handler_result_status(d.pop("status"))

        attempts = d.pop("attempts")

        acknowledged = d.pop("acknowledged")

        code = d.pop("code", UNSET)

        _event_assertion = d.pop("event_assertion", UNSET)
        event_assertion: ReleaseEventHandlerEventEvidence | Unset
        if isinstance(_event_assertion, Unset):
            event_assertion = UNSET
        else:
            event_assertion = ReleaseEventHandlerEventEvidence.from_dict(_event_assertion)

        _delivery = d.pop("delivery", UNSET)
        delivery: ReleaseEventHandlerDeliveryEvidence | Unset
        if isinstance(_delivery, Unset):
            delivery = UNSET
        else:
            delivery = ReleaseEventHandlerDeliveryEvidence.from_dict(_delivery)

        release_event_handler_result = cls(
            name=name,
            status=status,
            attempts=attempts,
            acknowledged=acknowledged,
            code=code,
            event_assertion=event_assertion,
            delivery=delivery,
        )

        release_event_handler_result.additional_properties = d
        return release_event_handler_result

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
