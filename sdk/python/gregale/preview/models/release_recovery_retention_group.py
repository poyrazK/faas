from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseRecoveryRetentionGroup")


@_attrs_define
class ReleaseRecoveryRetentionGroup:
    """Release recovery retention group."""

    from_: datetime.datetime
    until: datetime.datetime
    affected: int
    """Accounts that followed the path in the entry window."""
    eligible: int
    """Affected accounts with a completed follow-up window."""
    returned: int
    """Eligible accounts that matched the return step during follow-up."""
    rate: float | Unset = UNSET
    """Share of eligible accounts that returned. Omitted when no account is eligible."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        affected = self.affected

        eligible = self.eligible

        returned = self.returned

        rate = self.rate

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "affected": affected,
                "eligible": eligible,
                "returned": returned,
            }
        )
        if rate is not UNSET:
            field_dict["rate"] = rate

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        affected = d.pop("affected")

        eligible = d.pop("eligible")

        returned = d.pop("returned")

        rate = d.pop("rate", UNSET)

        release_recovery_retention_group = cls(
            from_=from_,
            until=until,
            affected=affected,
            eligible=eligible,
            returned=returned,
            rate=rate,
        )

        release_recovery_retention_group.additional_properties = d
        return release_recovery_retention_group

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
