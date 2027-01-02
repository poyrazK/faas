from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.api_route_callers import APIRouteCallers


T = TypeVar("T", bound="APIChange")


@_attrs_define
class APIChange:
    """One change that breaks clients written for the release before."""

    kind: str
    """What changed, such as operation_removed or property_required."""
    summary: str
    method: str | Unset = UNSET
    path: str | Unset = UNSET
    response_status: str | Unset = UNSET
    location: str | Unset = UNSET
    """The place in the request or response."""
    callers: APIRouteCallers | Unset = UNSET
    """Who called a changed route in the retained request telemetry."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind = self.kind

        summary = self.summary

        method = self.method

        path = self.path

        response_status = self.response_status

        location = self.location

        callers: dict[str, Any] | Unset = UNSET
        if not isinstance(self.callers, Unset):
            callers = self.callers.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "summary": summary,
            }
        )
        if method is not UNSET:
            field_dict["method"] = method
        if path is not UNSET:
            field_dict["path"] = path
        if response_status is not UNSET:
            field_dict["response_status"] = response_status
        if location is not UNSET:
            field_dict["location"] = location
        if callers is not UNSET:
            field_dict["callers"] = callers

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.api_route_callers import APIRouteCallers

        d = dict(src_dict)
        kind = d.pop("kind")

        summary = d.pop("summary")

        method = d.pop("method", UNSET)

        path = d.pop("path", UNSET)

        response_status = d.pop("response_status", UNSET)

        location = d.pop("location", UNSET)

        _callers = d.pop("callers", UNSET)
        callers: APIRouteCallers | Unset
        if isinstance(_callers, Unset):
            callers = UNSET
        else:
            callers = APIRouteCallers.from_dict(_callers)

        api_change = cls(
            kind=kind,
            summary=summary,
            method=method,
            path=path,
            response_status=response_status,
            location=location,
            callers=callers,
        )

        api_change.additional_properties = d
        return api_change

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
