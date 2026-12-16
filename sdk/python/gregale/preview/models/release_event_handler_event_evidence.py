from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_handler_event_evidence_status import (
    ReleaseEventHandlerEventEvidenceStatus,
    check_release_event_handler_event_evidence_status,
)

T = TypeVar("T", bound="ReleaseEventHandlerEventEvidence")


@_attrs_define
class ReleaseEventHandlerEventEvidence:
    """Identity and routing evidence for an event observed during a handler check."""

    source: str
    type_: str
    accepted_count: int
    """Accepted events of this source and type attributed to the fixture across attempts."""
    status: ReleaseEventHandlerEventEvidenceStatus
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        source = self.source

        type_ = self.type_

        accepted_count = self.accepted_count

        status: str = self.status

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "source": source,
                "type": type_,
                "accepted_count": accepted_count,
                "status": status,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        source = d.pop("source")

        type_ = d.pop("type")

        accepted_count = d.pop("accepted_count")

        status = check_release_event_handler_event_evidence_status(d.pop("status"))

        release_event_handler_event_evidence = cls(
            source=source,
            type_=type_,
            accepted_count=accepted_count,
            status=status,
        )

        release_event_handler_event_evidence.additional_properties = d
        return release_event_handler_event_evidence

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
