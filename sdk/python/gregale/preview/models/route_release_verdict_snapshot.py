from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.route_release_verdict_evidence import RouteReleaseVerdictEvidence


T = TypeVar("T", bound="RouteReleaseVerdictSnapshot")


@_attrs_define
class RouteReleaseVerdictSnapshot:
    """Immutable route release comparison evidence as saved for the candidate release."""

    evidence_sha256: str
    saved_at: datetime.datetime
    evidence: RouteReleaseVerdictEvidence
    """Versioned route, scope, window, and comparison data captured for a saved verdict."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        evidence_sha256 = self.evidence_sha256

        saved_at = self.saved_at.isoformat()

        evidence = self.evidence.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "evidence_sha256": evidence_sha256,
                "saved_at": saved_at,
                "evidence": evidence,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.route_release_verdict_evidence import RouteReleaseVerdictEvidence

        d = dict(src_dict)
        evidence_sha256 = d.pop("evidence_sha256")

        saved_at = datetime.datetime.fromisoformat(d.pop("saved_at"))

        evidence = RouteReleaseVerdictEvidence.from_dict(d.pop("evidence"))

        route_release_verdict_snapshot = cls(
            evidence_sha256=evidence_sha256,
            saved_at=saved_at,
            evidence=evidence,
        )

        route_release_verdict_snapshot.additional_properties = d
        return route_release_verdict_snapshot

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
