from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_change_feed import PostgresChangeFeed


T = TypeVar("T", bound="PostgresChangesPendingInstall")


@_attrs_define
class PostgresChangesPendingInstall:
    """Self-managed capture staged for installation in the customer database."""

    capture_id: UUID
    queue_name: str
    poll_interval_seconds: int
    feeds: list[PostgresChangeFeed]
    deployment_id: str | Unset = UNSET
    """Production deployment that staged this installation."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        capture_id = str(self.capture_id)

        queue_name = self.queue_name

        poll_interval_seconds = self.poll_interval_seconds

        feeds = []
        for feeds_item_data in self.feeds:
            feeds_item = feeds_item_data.to_dict()
            feeds.append(feeds_item)

        deployment_id = self.deployment_id

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "capture_id": capture_id,
                "queue_name": queue_name,
                "poll_interval_seconds": poll_interval_seconds,
                "feeds": feeds,
            }
        )
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_change_feed import PostgresChangeFeed

        d = dict(src_dict)
        capture_id = UUID(d.pop("capture_id"))

        queue_name = d.pop("queue_name")

        poll_interval_seconds = d.pop("poll_interval_seconds")

        feeds = []
        _feeds = d.pop("feeds")
        for feeds_item_data in _feeds:
            feeds_item = PostgresChangeFeed.from_dict(feeds_item_data)

            feeds.append(feeds_item)

        deployment_id = d.pop("deployment_id", UNSET)

        postgres_changes_pending_install = cls(
            capture_id=capture_id,
            queue_name=queue_name,
            poll_interval_seconds=poll_interval_seconds,
            feeds=feeds,
            deployment_id=deployment_id,
        )

        postgres_changes_pending_install.additional_properties = d
        return postgres_changes_pending_install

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
