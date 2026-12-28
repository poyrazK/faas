from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_profile_set_properties import AnalyticsProfileSetProperties


T = TypeVar("T", bound="AnalyticsProfileSet")


@_attrs_define
class AnalyticsProfileSet:
    """A change to one user's profile: up to 10 current string values, such as plan or company, that subject queries filter
    by (where profile.KEY) and break down by (by profile:KEY). Only a hash of the subject is stored. At least one of
    properties and unset is required.

    """

    subject: str
    """The user, or an anonymous identifier linked to one."""
    properties: AnalyticsProfileSetProperties | Unset = UNSET
    """Values to set. Other keys keep their values."""
    unset: list[str] | Unset = UNSET
    """Keys to remove from the profile."""

    def to_dict(self) -> dict[str, Any]:
        subject = self.subject

        properties: dict[str, Any] | Unset = UNSET
        if not isinstance(self.properties, Unset):
            properties = self.properties.to_dict()

        unset: list[str] | Unset = UNSET
        if not isinstance(self.unset, Unset):
            unset = self.unset

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "subject": subject,
            }
        )
        if properties is not UNSET:
            field_dict["properties"] = properties
        if unset is not UNSET:
            field_dict["unset"] = unset

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_profile_set_properties import AnalyticsProfileSetProperties

        d = dict(src_dict)
        subject = d.pop("subject")

        _properties = d.pop("properties", UNSET)
        properties: AnalyticsProfileSetProperties | Unset
        if isinstance(_properties, Unset):
            properties = UNSET
        else:
            properties = AnalyticsProfileSetProperties.from_dict(_properties)

        unset = cast(list[str], d.pop("unset", UNSET))

        analytics_profile_set = cls(
            subject=subject,
            properties=properties,
            unset=unset,
        )

        return analytics_profile_set
