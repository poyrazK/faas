from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_event_routing_impact_coverage import (
    ReleaseEventRoutingImpactCoverage,
    check_release_event_routing_impact_coverage,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_impact_finding import ReleaseEventRoutingImpactFinding


T = TypeVar("T", bound="ReleaseEventRoutingImpact")


@_attrs_define
class ReleaseEventRoutingImpact:
    """Receipt coverage and delivery impact for a production routing incident."""

    incident_id: UUID
    deployment_id: UUID
    window_start: datetime.datetime
    window_end: datetime.datetime
    observed_at: datetime.datetime
    coverage: ReleaseEventRoutingImpactCoverage
    examined_count: int
    matched_count: int
    missed_subscriber_count: int
    extra_subscriber_count: int
    unverified_count: int
    findings: list[ReleaseEventRoutingImpactFinding]
    scanned_from: datetime.datetime | Unset = UNSET
    scanned_through: datetime.datetime | Unset = UNSET
    coverage_reasons: list[str] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        incident_id = str(self.incident_id)

        deployment_id = str(self.deployment_id)

        window_start = self.window_start.isoformat()

        window_end = self.window_end.isoformat()

        observed_at = self.observed_at.isoformat()

        coverage: str = self.coverage

        examined_count = self.examined_count

        matched_count = self.matched_count

        missed_subscriber_count = self.missed_subscriber_count

        extra_subscriber_count = self.extra_subscriber_count

        unverified_count = self.unverified_count

        findings = []
        for findings_item_data in self.findings:
            findings_item = findings_item_data.to_dict()
            findings.append(findings_item)

        scanned_from: str | Unset = UNSET
        if not isinstance(self.scanned_from, Unset):
            scanned_from = self.scanned_from.isoformat()

        scanned_through: str | Unset = UNSET
        if not isinstance(self.scanned_through, Unset):
            scanned_through = self.scanned_through.isoformat()

        coverage_reasons: list[str] | Unset = UNSET
        if not isinstance(self.coverage_reasons, Unset):
            coverage_reasons = self.coverage_reasons

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "incident_id": incident_id,
                "deployment_id": deployment_id,
                "window_start": window_start,
                "window_end": window_end,
                "observed_at": observed_at,
                "coverage": coverage,
                "examined_count": examined_count,
                "matched_count": matched_count,
                "missed_subscriber_count": missed_subscriber_count,
                "extra_subscriber_count": extra_subscriber_count,
                "unverified_count": unverified_count,
                "findings": findings,
            }
        )
        if scanned_from is not UNSET:
            field_dict["scanned_from"] = scanned_from
        if scanned_through is not UNSET:
            field_dict["scanned_through"] = scanned_through
        if coverage_reasons is not UNSET:
            field_dict["coverage_reasons"] = coverage_reasons

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_impact_finding import ReleaseEventRoutingImpactFinding

        d = dict(src_dict)
        incident_id = UUID(d.pop("incident_id"))

        deployment_id = UUID(d.pop("deployment_id"))

        window_start = datetime.datetime.fromisoformat(d.pop("window_start"))

        window_end = datetime.datetime.fromisoformat(d.pop("window_end"))

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        coverage = check_release_event_routing_impact_coverage(d.pop("coverage"))

        examined_count = d.pop("examined_count")

        matched_count = d.pop("matched_count")

        missed_subscriber_count = d.pop("missed_subscriber_count")

        extra_subscriber_count = d.pop("extra_subscriber_count")

        unverified_count = d.pop("unverified_count")

        findings = []
        _findings = d.pop("findings")
        for findings_item_data in _findings:
            findings_item = ReleaseEventRoutingImpactFinding.from_dict(findings_item_data)

            findings.append(findings_item)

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

        coverage_reasons = cast(list[str], d.pop("coverage_reasons", UNSET))

        release_event_routing_impact = cls(
            incident_id=incident_id,
            deployment_id=deployment_id,
            window_start=window_start,
            window_end=window_end,
            observed_at=observed_at,
            coverage=coverage,
            examined_count=examined_count,
            matched_count=matched_count,
            missed_subscriber_count=missed_subscriber_count,
            extra_subscriber_count=extra_subscriber_count,
            unverified_count=unverified_count,
            findings=findings,
            scanned_from=scanned_from,
            scanned_through=scanned_through,
            coverage_reasons=coverage_reasons,
        )

        release_event_routing_impact.additional_properties = d
        return release_event_routing_impact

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
