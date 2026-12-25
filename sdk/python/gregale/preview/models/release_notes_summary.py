from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_notes_summary_state import ReleaseNotesSummaryState, check_release_notes_summary_state
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseNotesSummary")


@_attrs_define
class ReleaseNotesSummary:
    """A short text an AI model wrote from the commit subjects."""

    id: UUID
    state: ReleaseNotesSummaryState
    model: str
    created_at: datetime.datetime
    text: str | Unset = UNSET
    error_code: str | Unset = UNSET
    finished_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        state: str = self.state

        model = self.model

        created_at = self.created_at.isoformat()

        text = self.text

        error_code = self.error_code

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "state": state,
                "model": model,
                "created_at": created_at,
            }
        )
        if text is not UNSET:
            field_dict["text"] = text
        if error_code is not UNSET:
            field_dict["error_code"] = error_code
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        state = check_release_notes_summary_state(d.pop("state"))

        model = d.pop("model")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        text = d.pop("text", UNSET)

        error_code = d.pop("error_code", UNSET)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        release_notes_summary = cls(
            id=id,
            state=state,
            model=model,
            created_at=created_at,
            text=text,
            error_code=error_code,
            finished_at=finished_at,
        )

        release_notes_summary.additional_properties = d
        return release_notes_summary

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
