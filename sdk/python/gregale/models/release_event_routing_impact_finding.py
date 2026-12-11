from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_impact_finding_kind import (
    ReleaseEventRoutingImpactFindingKind,
    check_release_event_routing_impact_finding_kind,
)

if TYPE_CHECKING:
    from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt


T = TypeVar("T", bound="ReleaseEventRoutingImpactFinding")


@_attrs_define
class ReleaseEventRoutingImpactFinding:
    """A categorized finding for an original event affected by a routing incident."""

    kind: ReleaseEventRoutingImpactFindingKind
    receipt: ReleaseEventRecoveryReceipt
    """An original event receipt with evidence relevant to release recovery."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        receipt = self.receipt.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "receipt": receipt,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_recovery_receipt import ReleaseEventRecoveryReceipt

        d = dict(src_dict)
        kind = check_release_event_routing_impact_finding_kind(d.pop("kind"))

        receipt = ReleaseEventRecoveryReceipt.from_dict(d.pop("receipt"))

        release_event_routing_impact_finding = cls(
            kind=kind,
            receipt=receipt,
        )

        release_event_routing_impact_finding.additional_properties = d
        return release_event_routing_impact_finding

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
