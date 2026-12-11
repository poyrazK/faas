from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="CacheRefreshRequest")


@_attrs_define
class CacheRefreshRequest:
    """A request to refresh public responses or restore the previous response snapshot."""

    undo_receipt_id: UUID | Unset = UNSET
    """Undo this confirmed publish. Omit all other fields."""
    retain_previous: bool | Unset = False
    """Keep one eligible previous verified snapshot for undo. Requires expected_release_id."""
    host: str | Unset = UNSET
    """Exact verified hostname attached to this app. Defaults to its Gregale hostname."""
    allow_wake: bool | Unset = False
    """Allow this publish to wake a parked app."""
    expected_release_id: str | Unset = UNSET
    """Optional case-sensitive release ID. Every response must return this ID in one X-Content-Version header. Use
    visible ASCII without commas or spaces."""
    additional_rule_ids: list[str] | Unset = UNSET
    """Additional rules for distinct exact GET paths on the same app and hostname."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        undo_receipt_id: str | Unset = UNSET
        if not isinstance(self.undo_receipt_id, Unset):
            undo_receipt_id = str(self.undo_receipt_id)

        retain_previous = self.retain_previous

        host = self.host

        allow_wake = self.allow_wake

        expected_release_id = self.expected_release_id

        additional_rule_ids: list[str] | Unset = UNSET
        if not isinstance(self.additional_rule_ids, Unset):
            additional_rule_ids = self.additional_rule_ids

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if undo_receipt_id is not UNSET:
            field_dict["undo_receipt_id"] = undo_receipt_id
        if retain_previous is not UNSET:
            field_dict["retain_previous"] = retain_previous
        if host is not UNSET:
            field_dict["host"] = host
        if allow_wake is not UNSET:
            field_dict["allow_wake"] = allow_wake
        if expected_release_id is not UNSET:
            field_dict["expected_release_id"] = expected_release_id
        if additional_rule_ids is not UNSET:
            field_dict["additional_rule_ids"] = additional_rule_ids

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        _undo_receipt_id = d.pop("undo_receipt_id", UNSET)
        undo_receipt_id: UUID | Unset
        if isinstance(_undo_receipt_id, Unset):
            undo_receipt_id = UNSET
        else:
            undo_receipt_id = UUID(_undo_receipt_id)

        retain_previous = d.pop("retain_previous", UNSET)

        host = d.pop("host", UNSET)

        allow_wake = d.pop("allow_wake", UNSET)

        expected_release_id = d.pop("expected_release_id", UNSET)

        additional_rule_ids = cast(list[str], d.pop("additional_rule_ids", UNSET))

        cache_refresh_request = cls(
            undo_receipt_id=undo_receipt_id,
            retain_previous=retain_previous,
            host=host,
            allow_wake=allow_wake,
            expected_release_id=expected_release_id,
            additional_rule_ids=additional_rule_ids,
        )

        cache_refresh_request.additional_properties = d
        return cache_refresh_request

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
