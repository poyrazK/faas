from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_feedback_thread import PreviewFeedbackThread


T = TypeVar("T", bound="PreviewFeedback")


@_attrs_define
class PreviewFeedback:
    """Private, bounded review threads for the recorded PR preview. Requires app read scope."""

    open_count: int
    threads: list[PreviewFeedbackThread]
    more: bool
    review_url: str | Unset = UNSET
    """Signed-in dashboard link."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        open_count = self.open_count

        threads = []
        for threads_item_data in self.threads:
            threads_item = threads_item_data.to_dict()
            threads.append(threads_item)

        more = self.more

        review_url = self.review_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "open_count": open_count,
                "threads": threads,
                "more": more,
            }
        )
        if review_url is not UNSET:
            field_dict["review_url"] = review_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_feedback_thread import PreviewFeedbackThread

        d = dict(src_dict)
        open_count = d.pop("open_count")

        threads = []
        _threads = d.pop("threads")
        for threads_item_data in _threads:
            threads_item = PreviewFeedbackThread.from_dict(threads_item_data)

            threads.append(threads_item)

        more = d.pop("more")

        review_url = d.pop("review_url", UNSET)

        preview_feedback = cls(
            open_count=open_count,
            threads=threads,
            more=more,
            review_url=review_url,
        )

        preview_feedback.additional_properties = d
        return preview_feedback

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
