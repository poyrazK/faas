from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_browser_fix_comparison_outcome import (
    PreviewBrowserFixComparisonOutcome,
    check_preview_browser_fix_comparison_outcome,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_browser_check import PreviewBrowserCheck
    from ..models.preview_browser_fix_comparison_recheck import PreviewBrowserFixComparisonRecheck


T = TypeVar("T", bound="PreviewBrowserFixComparison")


@_attrs_define
class PreviewBrowserFixComparison:
    """The original and replacement browser runs for a preview fix."""

    preview: str
    outcome: PreviewBrowserFixComparisonOutcome
    detail: str
    before: PreviewBrowserCheck
    """Browser verification tied to the selected release or PR workload set and GitHub Actions run."""
    recheck: PreviewBrowserFixComparisonRecheck
    after: PreviewBrowserCheck | Unset = UNSET
    """Browser verification tied to the selected release or PR workload set and GitHub Actions run."""
    comparison_url: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        preview = self.preview

        outcome: str = self.outcome

        detail = self.detail

        before = self.before.to_dict()

        recheck = self.recheck.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        comparison_url = self.comparison_url

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "preview": preview,
                "outcome": outcome,
                "detail": detail,
                "before": before,
                "recheck": recheck,
            }
        )
        if after is not UNSET:
            field_dict["after"] = after
        if comparison_url is not UNSET:
            field_dict["comparison_url"] = comparison_url

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_browser_check import PreviewBrowserCheck
        from ..models.preview_browser_fix_comparison_recheck import PreviewBrowserFixComparisonRecheck

        d = dict(src_dict)
        preview = d.pop("preview")

        outcome = check_preview_browser_fix_comparison_outcome(d.pop("outcome"))

        detail = d.pop("detail")

        before = PreviewBrowserCheck.from_dict(d.pop("before"))

        recheck = PreviewBrowserFixComparisonRecheck.from_dict(d.pop("recheck"))

        _after = d.pop("after", UNSET)
        after: PreviewBrowserCheck | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = PreviewBrowserCheck.from_dict(_after)

        comparison_url = d.pop("comparison_url", UNSET)

        preview_browser_fix_comparison = cls(
            preview=preview,
            outcome=outcome,
            detail=detail,
            before=before,
            recheck=recheck,
            after=after,
            comparison_url=comparison_url,
        )

        preview_browser_fix_comparison.additional_properties = d
        return preview_browser_fix_comparison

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
