from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.visual_check_state import VisualCheckState, check_visual_check_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.visual_check_page import VisualCheckPage


T = TypeVar("T", bound="VisualCheck")


@_attrs_define
class VisualCheck:
    """How a release's pages look next to the release before it."""

    deployment_id: UUID
    app: str
    state: VisualCheckState
    """first means there was nothing to compare with. failed means a page could not be compared."""
    width: int
    max_difference_percent: float
    pages: list[VisualCheckPage]
    holding: bool
    """The release takes no more traffic until the check passes or someone accepts it."""
    detail: str | Unset = UNSET
    """Why the check failed, or why it is tried again."""
    base_deployment_id: UUID | Unset = UNSET
    """The release it was compared with."""
    finished_at: datetime.datetime | Unset = UNSET
    accepted_at: datetime.datetime | Unset = UNSET
    accepted_by: str | Unset = UNSET
    accept_comment: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        deployment_id = str(self.deployment_id)

        app = self.app

        state: str = self.state

        width = self.width

        max_difference_percent = self.max_difference_percent

        pages = []
        for pages_item_data in self.pages:
            pages_item = pages_item_data.to_dict()
            pages.append(pages_item)

        holding = self.holding

        detail = self.detail

        base_deployment_id: str | Unset = UNSET
        if not isinstance(self.base_deployment_id, Unset):
            base_deployment_id = str(self.base_deployment_id)

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        accepted_at: str | Unset = UNSET
        if not isinstance(self.accepted_at, Unset):
            accepted_at = self.accepted_at.isoformat()

        accepted_by = self.accepted_by

        accept_comment = self.accept_comment

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "deployment_id": deployment_id,
                "app": app,
                "state": state,
                "width": width,
                "max_difference_percent": max_difference_percent,
                "pages": pages,
                "holding": holding,
            }
        )
        if detail is not UNSET:
            field_dict["detail"] = detail
        if base_deployment_id is not UNSET:
            field_dict["base_deployment_id"] = base_deployment_id
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if accepted_at is not UNSET:
            field_dict["accepted_at"] = accepted_at
        if accepted_by is not UNSET:
            field_dict["accepted_by"] = accepted_by
        if accept_comment is not UNSET:
            field_dict["accept_comment"] = accept_comment

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.visual_check_page import VisualCheckPage

        d = dict(src_dict)
        deployment_id = UUID(d.pop("deployment_id"))

        app = d.pop("app")

        state = check_visual_check_state(d.pop("state"))

        width = d.pop("width")

        max_difference_percent = d.pop("max_difference_percent")

        pages = []
        _pages = d.pop("pages")
        for pages_item_data in _pages:
            pages_item = VisualCheckPage.from_dict(pages_item_data)

            pages.append(pages_item)

        holding = d.pop("holding")

        detail = d.pop("detail", UNSET)

        _base_deployment_id = d.pop("base_deployment_id", UNSET)
        base_deployment_id: UUID | Unset
        if isinstance(_base_deployment_id, Unset):
            base_deployment_id = UNSET
        else:
            base_deployment_id = UUID(_base_deployment_id)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        _accepted_at = d.pop("accepted_at", UNSET)
        accepted_at: datetime.datetime | Unset
        if isinstance(_accepted_at, Unset):
            accepted_at = UNSET
        else:
            accepted_at = datetime.datetime.fromisoformat(_accepted_at)

        accepted_by = d.pop("accepted_by", UNSET)

        accept_comment = d.pop("accept_comment", UNSET)

        visual_check = cls(
            deployment_id=deployment_id,
            app=app,
            state=state,
            width=width,
            max_difference_percent=max_difference_percent,
            pages=pages,
            holding=holding,
            detail=detail,
            base_deployment_id=base_deployment_id,
            finished_at=finished_at,
            accepted_at=accepted_at,
            accepted_by=accepted_by,
            accept_comment=accept_comment,
        )

        visual_check.additional_properties = d
        return visual_check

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
