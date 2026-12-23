from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="RetentionAlertCohort")


@_attrs_define
class RetentionAlertCohort:
    """Retention alert cohort."""

    from_: datetime.datetime
    """Inclusive UTC entry start."""
    until: datetime.datetime
    """Exclusive UTC entry end."""
    eligible: int
    returned: int
    rate: float
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        eligible = self.eligible

        returned = self.returned

        rate = self.rate

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "eligible": eligible,
                "returned": returned,
                "rate": rate,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        eligible = d.pop("eligible")

        returned = d.pop("returned")

        rate = d.pop("rate")

        retention_alert_cohort = cls(
            from_=from_,
            until=until,
            eligible=eligible,
            returned=returned,
            rate=rate,
        )

        retention_alert_cohort.additional_properties = d
        return retention_alert_cohort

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
