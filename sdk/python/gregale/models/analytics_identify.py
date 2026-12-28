from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_identify_properties import AnalyticsIdentifyProperties


T = TypeVar("T", bound="AnalyticsIdentify")


@_attrs_define
class AnalyticsIdentify:
    """Says an anonymous identifier, such as one a web page kept before sign-in, is a user. Only hashes of both identifiers
    are stored.

    """

    anonymous_id: str
    subject: str
    properties: AnalyticsIdentifyProperties | Unset = UNSET
    """Profile values to set for the user, such as plan or company. Values already on the profile under other keys
    are kept."""

    def to_dict(self) -> dict[str, Any]:
        anonymous_id = self.anonymous_id

        subject = self.subject

        properties: dict[str, Any] | Unset = UNSET
        if not isinstance(self.properties, Unset):
            properties = self.properties.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "anonymous_id": anonymous_id,
                "subject": subject,
            }
        )
        if properties is not UNSET:
            field_dict["properties"] = properties

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_identify_properties import AnalyticsIdentifyProperties

        d = dict(src_dict)
        anonymous_id = d.pop("anonymous_id")

        subject = d.pop("subject")

        _properties = d.pop("properties", UNSET)
        properties: AnalyticsIdentifyProperties | Unset
        if isinstance(_properties, Unset):
            properties = UNSET
        else:
            properties = AnalyticsIdentifyProperties.from_dict(_properties)

        analytics_identify = cls(
            anonymous_id=anonymous_id,
            subject=subject,
            properties=properties,
        )

        return analytics_identify
