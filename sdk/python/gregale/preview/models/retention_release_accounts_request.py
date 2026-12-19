from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.retention_release_accounts_request_outcome import (
    RetentionReleaseAccountsRequestOutcome,
    check_retention_release_accounts_request_outcome,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="RetentionReleaseAccountsRequest")


@_attrs_define
class RetentionReleaseAccountsRequest:
    """Retention release accounts request."""

    breakdown: str
    """Flag variant row from this review."""
    outcome: RetentionReleaseAccountsRequestOutcome
    after: UUID | Unset = UNSET
    """Cursor from the previous page (in RetentionReleaseAccountsRequest)."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        breakdown = self.breakdown

        outcome: str = self.outcome

        after: str | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = str(self.after)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "breakdown": breakdown,
                "outcome": outcome,
            }
        )
        if after is not UNSET:
            field_dict["after"] = after

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        breakdown = d.pop("breakdown")

        outcome = check_retention_release_accounts_request_outcome(d.pop("outcome"))

        _after = d.pop("after", UNSET)
        after: UUID | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = UUID(_after)

        retention_release_accounts_request = cls(
            breakdown=breakdown,
            outcome=outcome,
            after=after,
        )

        retention_release_accounts_request.additional_properties = d
        return retention_release_accounts_request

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
