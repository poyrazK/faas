from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.email_standing import EmailStanding


T = TypeVar("T", bound="EmailUsage")


@_attrs_define
class EmailUsage:
    """The account's email use this UTC month against its plan."""

    plan: str
    allowance: int
    """Emails the plan includes each UTC month."""
    month: int
    today: int
    pending: int
    daily_limit: int
    """Today's send cap: a new sender's ramp, or the account daily limit."""
    standing: EmailStanding
    """The account's sending standing. Paused, suspended and held accounts cannot send until Gregale reviews them."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        plan = self.plan

        allowance = self.allowance

        month = self.month

        today = self.today

        pending = self.pending

        daily_limit = self.daily_limit

        standing = self.standing.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "plan": plan,
                "allowance": allowance,
                "month": month,
                "today": today,
                "pending": pending,
                "daily_limit": daily_limit,
                "standing": standing,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.email_standing import EmailStanding

        d = dict(src_dict)
        plan = d.pop("plan")

        allowance = d.pop("allowance")

        month = d.pop("month")

        today = d.pop("today")

        pending = d.pop("pending")

        daily_limit = d.pop("daily_limit")

        standing = EmailStanding.from_dict(d.pop("standing"))

        email_usage = cls(
            plan=plan,
            allowance=allowance,
            month=month,
            today=today,
            pending=pending,
            daily_limit=daily_limit,
            standing=standing,
        )

        email_usage.additional_properties = d
        return email_usage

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
