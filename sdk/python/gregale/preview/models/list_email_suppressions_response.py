from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.email_suppression import EmailSuppression


T = TypeVar("T", bound="ListEmailSuppressionsResponse")


@_attrs_define
class ListEmailSuppressionsResponse:
    """One page of suppressed addresses in address order."""

    suppressions: list[EmailSuppression]
    next_: str | Unset = UNSET
    """Cursor for the next page of suppressions; pass it as after."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        suppressions = []
        for suppressions_item_data in self.suppressions:
            suppressions_item = suppressions_item_data.to_dict()
            suppressions.append(suppressions_item)

        next_ = self.next_

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "suppressions": suppressions,
            }
        )
        if next_ is not UNSET:
            field_dict["next"] = next_

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.email_suppression import EmailSuppression

        d = dict(src_dict)
        suppressions = []
        _suppressions = d.pop("suppressions")
        for suppressions_item_data in _suppressions:
            suppressions_item = EmailSuppression.from_dict(suppressions_item_data)

            suppressions.append(suppressions_item)

        next_ = d.pop("next", UNSET)

        list_email_suppressions_response = cls(
            suppressions=suppressions,
            next_=next_,
        )

        list_email_suppressions_response.additional_properties = d
        return list_email_suppressions_response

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
