from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="DocsFeedbackRequest")


@_attrs_define
class DocsFeedbackRequest:
    """One report about a customer docs page."""

    page: str
    """Docs page slug, such as rollouts."""
    feedback: str
    """What is wrong and what the page should say."""
    section: str | Unset = UNSET
    """The heading or its anchor, when one section is wrong."""

    def to_dict(self) -> dict[str, Any]:
        page = self.page

        feedback = self.feedback

        section = self.section

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "page": page,
                "feedback": feedback,
            }
        )
        if section is not UNSET:
            field_dict["section"] = section

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        page = d.pop("page")

        feedback = d.pop("feedback")

        section = d.pop("section", UNSET)

        docs_feedback_request = cls(
            page=page,
            feedback=feedback,
            section=section,
        )

        return docs_feedback_request
