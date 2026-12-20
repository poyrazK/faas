from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_accounts_page import InsightFunnelAccountsPage
    from ..models.insight_funnel_drop_off_path import InsightFunnelDropOffPath


T = TypeVar("T", bound="InsightFunnelDropOffResult")


@_attrs_define
class InsightFunnelDropOffResult:
    """Insight funnel drop off result."""

    from_: datetime.datetime
    until: datetime.datetime
    """Funnel entry range end and the observation cutoff used for drop-off paths."""
    total: int
    """Accounts that missed the next step by the end of their conversion window."""
    open_windows: int
    """Accounts that had yet to reach the next step and still had time left in their conversion window."""
    truncated: bool
    paths: list[InsightFunnelDropOffPath]
    account_page: InsightFunnelAccountsPage | Unset = UNSET
    """Insight funnel accounts page."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        total = self.total

        open_windows = self.open_windows

        truncated = self.truncated

        paths = []
        for paths_item_data in self.paths:
            paths_item = paths_item_data.to_dict()
            paths.append(paths_item)

        account_page: dict[str, Any] | Unset = UNSET
        if not isinstance(self.account_page, Unset):
            account_page = self.account_page.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "total": total,
                "open_windows": open_windows,
                "truncated": truncated,
                "paths": paths,
            }
        )
        if account_page is not UNSET:
            field_dict["account_page"] = account_page

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_accounts_page import InsightFunnelAccountsPage
        from ..models.insight_funnel_drop_off_path import InsightFunnelDropOffPath

        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        total = d.pop("total")

        open_windows = d.pop("open_windows")

        truncated = d.pop("truncated")

        paths = []
        _paths = d.pop("paths")
        for paths_item_data in _paths:
            paths_item = InsightFunnelDropOffPath.from_dict(paths_item_data)

            paths.append(paths_item)

        _account_page = d.pop("account_page", UNSET)
        account_page: InsightFunnelAccountsPage | Unset
        if isinstance(_account_page, Unset):
            account_page = UNSET
        else:
            account_page = InsightFunnelAccountsPage.from_dict(_account_page)

        insight_funnel_drop_off_result = cls(
            from_=from_,
            until=until,
            total=total,
            open_windows=open_windows,
            truncated=truncated,
            paths=paths,
            account_page=account_page,
        )

        insight_funnel_drop_off_result.additional_properties = d
        return insight_funnel_drop_off_result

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
