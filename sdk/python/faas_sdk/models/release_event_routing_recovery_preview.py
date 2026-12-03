from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, Self, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_receipt_evidence import (
        ReleaseEventRoutingReceiptEvidence,
    )
    from ..models.release_event_routing_recovery_group import (
        ReleaseEventRoutingRecoveryGroup,
    )


T = TypeVar("T", bound="ReleaseEventRoutingRecoveryPreview")


@_attrs_define
class ReleaseEventRoutingRecoveryPreview:
    incident_id: UUID
    subscriber_app: str
    subscriber_deployment_id: UUID
    groups: list[ReleaseEventRoutingRecoveryGroup]
    window_start: datetime.datetime | Unset = UNSET
    """ Fixed start of the incident window. """
    window_end: datetime.datetime | Unset = UNSET
    """ Exclusive end of the incident window. """
    scanned_from: datetime.datetime | Unset = UNSET
    """ Oldest acceptance boundary reached by this page. """
    scanned_through: datetime.datetime | Unset = UNSET
    """ Newest acceptance boundary for this page. """
    examined_count: int | Unset = UNSET
    """ Publisher receipts evaluated on this page. """
    unverified_count: int | Unset = UNSET
    """ Publisher receipts with unverified delivery evidence on this page. """
    unverified_receipts: list[ReleaseEventRoutingReceiptEvidence] | Unset = UNSET
    """ Receipt links and reasons for the unverified outcomes on this page. """
    coverage_reasons: list[str] | Unset = UNSET
    """ Known gaps in historical evidence such as receipt_retention or incident_start_unverified. """
    next_cursor: str | Unset = UNSET
    """ Fetch older receipts for this incident with the after query parameter. """
    partial: bool | Unset = UNSET
    """ Additional pages remain or this page encountered a historical coverage gap or an unverified outcome. """
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        incident_id = str(self.incident_id)

        subscriber_app = self.subscriber_app

        subscriber_deployment_id = str(self.subscriber_deployment_id)

        groups = []
        for groups_item_data in self.groups:
            groups_item = groups_item_data.to_dict()
            groups.append(groups_item)

        window_start: str | Unset = UNSET
        if not isinstance(self.window_start, Unset):
            window_start = self.window_start.isoformat()

        window_end: str | Unset = UNSET
        if not isinstance(self.window_end, Unset):
            window_end = self.window_end.isoformat()

        scanned_from: str | Unset = UNSET
        if not isinstance(self.scanned_from, Unset):
            scanned_from = self.scanned_from.isoformat()

        scanned_through: str | Unset = UNSET
        if not isinstance(self.scanned_through, Unset):
            scanned_through = self.scanned_through.isoformat()

        examined_count = self.examined_count

        unverified_count = self.unverified_count

        unverified_receipts: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.unverified_receipts, Unset):
            unverified_receipts = []
            for unverified_receipts_item_data in self.unverified_receipts:
                unverified_receipts_item = unverified_receipts_item_data.to_dict()
                unverified_receipts.append(unverified_receipts_item)

        coverage_reasons: list[str] | Unset = UNSET
        if not isinstance(self.coverage_reasons, Unset):
            coverage_reasons = self.coverage_reasons

        next_cursor = self.next_cursor

        partial = self.partial

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "incident_id": incident_id,
                "subscriber_app": subscriber_app,
                "subscriber_deployment_id": subscriber_deployment_id,
                "groups": groups,
            }
        )
        if window_start is not UNSET:
            field_dict["window_start"] = window_start
        if window_end is not UNSET:
            field_dict["window_end"] = window_end
        if scanned_from is not UNSET:
            field_dict["scanned_from"] = scanned_from
        if scanned_through is not UNSET:
            field_dict["scanned_through"] = scanned_through
        if examined_count is not UNSET:
            field_dict["examined_count"] = examined_count
        if unverified_count is not UNSET:
            field_dict["unverified_count"] = unverified_count
        if unverified_receipts is not UNSET:
            field_dict["unverified_receipts"] = unverified_receipts
        if coverage_reasons is not UNSET:
            field_dict["coverage_reasons"] = coverage_reasons
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor
        if partial is not UNSET:
            field_dict["partial"] = partial

        return field_dict

    @classmethod
    def from_dict(cls, src_dict: Mapping[str, Any]) -> Self:
        from ..models.release_event_routing_receipt_evidence import (
            ReleaseEventRoutingReceiptEvidence,
        )
        from ..models.release_event_routing_recovery_group import (
            ReleaseEventRoutingRecoveryGroup,
        )

        d = dict(src_dict)
        incident_id = UUID(d.pop("incident_id"))

        subscriber_app = d.pop("subscriber_app")

        subscriber_deployment_id = UUID(d.pop("subscriber_deployment_id"))

        groups = []
        _groups = d.pop("groups")
        for groups_item_data in _groups:
            groups_item = ReleaseEventRoutingRecoveryGroup.from_dict(groups_item_data)

            groups.append(groups_item)

        _window_start = d.pop("window_start", UNSET)
        window_start: datetime.datetime | Unset
        if isinstance(_window_start, Unset):
            window_start = UNSET
        else:
            window_start = datetime.datetime.fromisoformat(_window_start)

        _window_end = d.pop("window_end", UNSET)
        window_end: datetime.datetime | Unset
        if isinstance(_window_end, Unset):
            window_end = UNSET
        else:
            window_end = datetime.datetime.fromisoformat(_window_end)

        _scanned_from = d.pop("scanned_from", UNSET)
        scanned_from: datetime.datetime | Unset
        if isinstance(_scanned_from, Unset):
            scanned_from = UNSET
        else:
            scanned_from = datetime.datetime.fromisoformat(_scanned_from)

        _scanned_through = d.pop("scanned_through", UNSET)
        scanned_through: datetime.datetime | Unset
        if isinstance(_scanned_through, Unset):
            scanned_through = UNSET
        else:
            scanned_through = datetime.datetime.fromisoformat(_scanned_through)

        examined_count = d.pop("examined_count", UNSET)

        unverified_count = d.pop("unverified_count", UNSET)

        _unverified_receipts = d.pop("unverified_receipts", UNSET)
        unverified_receipts: list[ReleaseEventRoutingReceiptEvidence] | Unset = UNSET
        if _unverified_receipts is not UNSET:
            unverified_receipts = []
            for unverified_receipts_item_data in _unverified_receipts:
                unverified_receipts_item = ReleaseEventRoutingReceiptEvidence.from_dict(
                    unverified_receipts_item_data
                )

                unverified_receipts.append(unverified_receipts_item)

        coverage_reasons = cast(list[str], d.pop("coverage_reasons", UNSET))

        next_cursor = d.pop("next_cursor", UNSET)

        partial = d.pop("partial", UNSET)

        release_event_routing_recovery_preview = cls(
            incident_id=incident_id,
            subscriber_app=subscriber_app,
            subscriber_deployment_id=subscriber_deployment_id,
            groups=groups,
            window_start=window_start,
            window_end=window_end,
            scanned_from=scanned_from,
            scanned_through=scanned_through,
            examined_count=examined_count,
            unverified_count=unverified_count,
            unverified_receipts=unverified_receipts,
            coverage_reasons=coverage_reasons,
            next_cursor=next_cursor,
            partial=partial,
        )

        release_event_routing_recovery_preview.additional_properties = d
        return release_event_routing_recovery_preview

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
