from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_request_trace_status import PreviewRequestTraceStatus, check_preview_request_trace_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_request_lookup import PreviewRequestLookup


T = TypeVar("T", bound="PreviewRequestTrace")


@_attrs_define
class PreviewRequestTrace:
    """Correlation data for an individual request captured by the preview gateway."""

    request_id: str
    trace_id: str
    status: PreviewRequestTraceStatus
    lookup: PreviewRequestLookup | Unset = UNSET
    """The app, workload, deployment and request identifiers used to retrieve retained preview diagnostics."""
    evidence_url: str | Unset = UNSET
    """Signed-in dashboard link for the captured request."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        request_id = self.request_id

        trace_id = self.trace_id

        status: str = self.status

        lookup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.lookup, Unset):
            lookup = self.lookup.to_dict()

        evidence_url = self.evidence_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "request_id": request_id,
                "trace_id": trace_id,
                "status": status,
            }
        )
        if lookup is not UNSET:
            field_dict["lookup"] = lookup
        if evidence_url is not UNSET:
            field_dict["evidence_url"] = evidence_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_request_lookup import PreviewRequestLookup

        d = dict(src_dict)
        request_id = d.pop("request_id")

        trace_id = d.pop("trace_id")

        status = check_preview_request_trace_status(d.pop("status"))

        _lookup = d.pop("lookup", UNSET)
        lookup: PreviewRequestLookup | Unset
        if isinstance(_lookup, Unset):
            lookup = UNSET
        else:
            lookup = PreviewRequestLookup.from_dict(_lookup)

        evidence_url = d.pop("evidence_url", UNSET)

        preview_request_trace = cls(
            request_id=request_id,
            trace_id=trace_id,
            status=status,
            lookup=lookup,
            evidence_url=evidence_url,
        )

        preview_request_trace.additional_properties = d
        return preview_request_trace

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
