from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="CreateReleaseNotesSummaryRequest")


@_attrs_define
class CreateReleaseNotesSummaryRequest:
    """Without integration_id, a model Gregale supplies writes the summary."""

    against: UUID | Unset = UNSET
    integration_id: UUID | Unset = UNSET
    model: str | Unset = UNSET
    """Required with integration_id."""
    regenerate: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        against: str | Unset = UNSET
        if not isinstance(self.against, Unset):
            against = str(self.against)

        integration_id: str | Unset = UNSET
        if not isinstance(self.integration_id, Unset):
            integration_id = str(self.integration_id)

        model = self.model

        regenerate = self.regenerate

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if against is not UNSET:
            field_dict["against"] = against
        if integration_id is not UNSET:
            field_dict["integration_id"] = integration_id
        if model is not UNSET:
            field_dict["model"] = model
        if regenerate is not UNSET:
            field_dict["regenerate"] = regenerate

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        _against = d.pop("against", UNSET)
        against: UUID | Unset
        if isinstance(_against, Unset):
            against = UNSET
        else:
            against = UUID(_against)

        _integration_id = d.pop("integration_id", UNSET)
        integration_id: UUID | Unset
        if isinstance(_integration_id, Unset):
            integration_id = UNSET
        else:
            integration_id = UUID(_integration_id)

        model = d.pop("model", UNSET)

        regenerate = d.pop("regenerate", UNSET)

        create_release_notes_summary_request = cls(
            against=against,
            integration_id=integration_id,
            model=model,
            regenerate=regenerate,
        )

        create_release_notes_summary_request.additional_properties = d
        return create_release_notes_summary_request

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
