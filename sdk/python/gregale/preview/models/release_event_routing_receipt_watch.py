from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_receipt_watch_status import (
    ReleaseEventRoutingReceiptWatchStatus,
    check_release_event_routing_receipt_watch_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt


T = TypeVar("T", bound="ReleaseEventRoutingReceiptWatch")


@_attrs_define
class ReleaseEventRoutingReceiptWatch:
    """A saved watch that tracks changes to the evidence for an unresolved receipt."""

    id: UUID
    incident_id: UUID
    deployment_id: UUID
    receipt: ReleaseEventRecoveryReceipt
    """An original event receipt with evidence relevant to release recovery."""
    status: ReleaseEventRoutingReceiptWatchStatus
    started_at: datetime.datetime
    finished_at: datetime.datetime | Unset = UNSET
    review_url: str | Unset = UNSET
    """Dashboard-relative path to recheck the exact watched receipt. Present for watches that became eligible for
    recovery."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        incident_id = str(self.incident_id)

        deployment_id = str(self.deployment_id)

        receipt = self.receipt.to_dict()

        status: str = self.status

        started_at = self.started_at.isoformat()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        review_url = self.review_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "incident_id": incident_id,
                "deployment_id": deployment_id,
                "receipt": receipt,
                "status": status,
                "started_at": started_at,
            }
        )
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if review_url is not UNSET:
            field_dict["review_url"] = review_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        incident_id = UUID(d.pop("incident_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        receipt = ReleaseEventRecoveryReceipt.from_dict(d.pop("receipt"))

        status = check_release_event_routing_receipt_watch_status(d.pop("status"))

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        review_url = d.pop("review_url", UNSET)

        release_event_routing_receipt_watch = cls(
            id=id,
            incident_id=incident_id,
            deployment_id=deployment_id,
            receipt=receipt,
            status=status,
            started_at=started_at,
            finished_at=finished_at,
            review_url=review_url,
        )

        release_event_routing_receipt_watch.additional_properties = d
        return release_event_routing_receipt_watch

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
