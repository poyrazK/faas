from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_dashboard_card_type_0 import AnalyticsDashboardCardType0
    from ..models.analytics_dashboard_card_type_1 import AnalyticsDashboardCardType1
    from ..models.analytics_dashboard_card_type_2 import AnalyticsDashboardCardType2
    from ..models.analytics_dashboard_card_type_3 import AnalyticsDashboardCardType3


T = TypeVar("T", bound="AnalyticsDashboard")


@_attrs_define
class AnalyticsDashboard:
    """Analytics dashboard."""

    id: UUID
    name: str
    report_keys: list[str]
    """Ordered keys of saved reports in this environment."""
    revision: int
    cards: (
        list[
            AnalyticsDashboardCardType0
            | AnalyticsDashboardCardType1
            | AnalyticsDashboardCardType2
            | AnalyticsDashboardCardType3
        ]
        | Unset
    ) = UNSET
    """Complete display order when the dashboard contains a saved comparison."""

    def to_dict(self) -> dict[str, Any]:
        from ..models.analytics_dashboard_card_type_0 import AnalyticsDashboardCardType0
        from ..models.analytics_dashboard_card_type_1 import AnalyticsDashboardCardType1
        from ..models.analytics_dashboard_card_type_2 import AnalyticsDashboardCardType2

        id = str(self.id)

        name = self.name

        report_keys = self.report_keys

        revision = self.revision

        cards: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.cards, Unset):
            cards = []
            for cards_item_data in self.cards:
                cards_item: dict[str, Any]
                if isinstance(cards_item_data, AnalyticsDashboardCardType0):
                    cards_item = cards_item_data.to_dict()
                elif isinstance(cards_item_data, AnalyticsDashboardCardType1):
                    cards_item = cards_item_data.to_dict()
                elif isinstance(cards_item_data, AnalyticsDashboardCardType2):
                    cards_item = cards_item_data.to_dict()
                else:
                    cards_item = cards_item_data.to_dict()

                cards.append(cards_item)

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "id": id,
                "name": name,
                "report_keys": report_keys,
                "revision": revision,
            }
        )
        if cards is not UNSET:
            field_dict["cards"] = cards

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_dashboard_card_type_0 import AnalyticsDashboardCardType0
        from ..models.analytics_dashboard_card_type_1 import AnalyticsDashboardCardType1
        from ..models.analytics_dashboard_card_type_2 import AnalyticsDashboardCardType2
        from ..models.analytics_dashboard_card_type_3 import AnalyticsDashboardCardType3

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        name = d.pop("name")

        report_keys = cast(list[str], d.pop("report_keys"))

        revision = d.pop("revision")

        _cards = d.pop("cards", UNSET)
        cards: (
            list[
                AnalyticsDashboardCardType0
                | AnalyticsDashboardCardType1
                | AnalyticsDashboardCardType2
                | AnalyticsDashboardCardType3
            ]
            | Unset
        ) = UNSET
        if _cards is not UNSET:
            cards = []
            for cards_item_data in _cards:

                def _parse_cards_item(
                    data: object,
                ) -> (
                    AnalyticsDashboardCardType0
                    | AnalyticsDashboardCardType1
                    | AnalyticsDashboardCardType2
                    | AnalyticsDashboardCardType3
                ):
                    try:
                        if not isinstance(data, dict):
                            raise TypeError()
                        componentsschemas_analytics_dashboard_card_type_0 = AnalyticsDashboardCardType0.from_dict(data)

                        return componentsschemas_analytics_dashboard_card_type_0
                    except (TypeError, ValueError, AttributeError, KeyError):
                        pass
                    try:
                        if not isinstance(data, dict):
                            raise TypeError()
                        componentsschemas_analytics_dashboard_card_type_1 = AnalyticsDashboardCardType1.from_dict(data)

                        return componentsschemas_analytics_dashboard_card_type_1
                    except (TypeError, ValueError, AttributeError, KeyError):
                        pass
                    try:
                        if not isinstance(data, dict):
                            raise TypeError()
                        componentsschemas_analytics_dashboard_card_type_2 = AnalyticsDashboardCardType2.from_dict(data)

                        return componentsschemas_analytics_dashboard_card_type_2
                    except (TypeError, ValueError, AttributeError, KeyError):
                        pass
                    if not isinstance(data, dict):
                        raise TypeError()
                    componentsschemas_analytics_dashboard_card_type_3 = AnalyticsDashboardCardType3.from_dict(data)

                    return componentsschemas_analytics_dashboard_card_type_3

                cards_item = _parse_cards_item(cards_item_data)

                cards.append(cards_item)

        analytics_dashboard = cls(
            id=id,
            name=name,
            report_keys=report_keys,
            revision=revision,
            cards=cards,
        )

        return analytics_dashboard
