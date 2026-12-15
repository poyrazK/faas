from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_contract_finding_side import (
    ReleaseDiffContractFindingSide,
    check_release_diff_contract_finding_side,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseDiffContractFinding")


@_attrs_define
class ReleaseDiffContractFinding:
    """A contract difference at a specific operation, response, or schema location."""

    kind: str
    """Machine-readable compatibility change or evidence gap."""
    path: str | Unset = UNSET
    method: str | Unset = UNSET
    response_status: str | Unset = UNSET
    media_type: str | Unset = UNSET
    """Response media type or range the finding applies to."""
    location: str | Unset = UNSET
    """JSON pointer into a request or response headers. Response schema locations use dotted paths."""
    side: ReleaseDiffContractFindingSide | Unset = UNSET
    before: bool | str | Unset = UNSET
    after: bool | str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind = self.kind

        path = self.path

        method = self.method

        response_status = self.response_status

        media_type = self.media_type

        location = self.location

        side: str | Unset = UNSET
        if not isinstance(self.side, Unset):
            side = self.side

        before: bool | str | Unset
        if isinstance(self.before, Unset):
            before = UNSET
        else:
            before = self.before

        after: bool | str | Unset
        if isinstance(self.after, Unset):
            after = UNSET
        else:
            after = self.after

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
            }
        )
        if path is not UNSET:
            field_dict["path"] = path
        if method is not UNSET:
            field_dict["method"] = method
        if response_status is not UNSET:
            field_dict["response_status"] = response_status
        if media_type is not UNSET:
            field_dict["media_type"] = media_type
        if location is not UNSET:
            field_dict["location"] = location
        if side is not UNSET:
            field_dict["side"] = side
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = d.pop("kind")

        path = d.pop("path", UNSET)

        method = d.pop("method", UNSET)

        response_status = d.pop("response_status", UNSET)

        media_type = d.pop("media_type", UNSET)

        location = d.pop("location", UNSET)

        _side = d.pop("side", UNSET)
        side: ReleaseDiffContractFindingSide | Unset
        if isinstance(_side, Unset):
            side = UNSET
        else:
            side = check_release_diff_contract_finding_side(_side)

        def _parse_before(data: object) -> bool | str | Unset:
            if isinstance(data, Unset):
                return data
            return cast(bool | str | Unset, data)

        before = _parse_before(d.pop("before", UNSET))

        def _parse_after(data: object) -> bool | str | Unset:
            if isinstance(data, Unset):
                return data
            return cast(bool | str | Unset, data)

        after = _parse_after(d.pop("after", UNSET))

        release_diff_contract_finding = cls(
            kind=kind,
            path=path,
            method=method,
            response_status=response_status,
            media_type=media_type,
            location=location,
            side=side,
            before=before,
            after=after,
        )

        release_diff_contract_finding.additional_properties = d
        return release_diff_contract_finding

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
