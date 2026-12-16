from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_promotion_timeline_scope import (
    PostgresPromotionTimelineScope,
    check_postgres_promotion_timeline_scope,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_timeline_event import PostgresPromotionTimelineEvent
    from ..models.postgres_promotion_timeline_snapshot import PostgresPromotionTimelineSnapshot
    from ..models.postgres_promotion_timeline_sources import PostgresPromotionTimelineSources
    from ..models.postgres_promotion_timeline_window import PostgresPromotionTimelineWindow


T = TypeVar("T", bound="PostgresPromotionTimeline")


@_attrs_define
class PostgresPromotionTimeline:
    """A promotion's PostgreSQL observations, release identity and follow-up actions."""

    promotion_id: UUID
    project_id: UUID
    project: str
    environment_id: UUID
    environment: str
    from_environment: str
    scope: PostgresPromotionTimelineScope
    checked_at: datetime.datetime
    sources: PostgresPromotionTimelineSources
    """The query and error evidence sources available for a promotion timeline."""
    events: list[PostgresPromotionTimelineEvent]
    database_id: UUID | Unset = UNSET
    previous_release_id: UUID | Unset = UNSET
    target_release_id: UUID | Unset = UNSET
    before: PostgresPromotionTimelineWindow | Unset = UNSET
    """The bounds and observation coverage for a promotion timeline interval."""
    after: PostgresPromotionTimelineWindow | Unset = UNSET
    """The bounds and observation coverage for a promotion timeline interval."""
    snapshot: PostgresPromotionTimelineSnapshot | Unset = UNSET
    """The saved observation timestamp and result used by release verification."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        promotion_id = str(self.promotion_id)

        project_id = str(self.project_id)

        project = self.project

        environment_id = str(self.environment_id)

        environment = self.environment

        from_environment = self.from_environment

        scope: str = self.scope

        checked_at = self.checked_at.isoformat()

        sources = self.sources.to_dict()

        events = []
        for events_item_data in self.events:
            events_item = events_item_data.to_dict()
            events.append(events_item)

        database_id: str | Unset = UNSET
        if not isinstance(self.database_id, Unset):
            database_id = str(self.database_id)

        previous_release_id: str | Unset = UNSET
        if not isinstance(self.previous_release_id, Unset):
            previous_release_id = str(self.previous_release_id)

        target_release_id: str | Unset = UNSET
        if not isinstance(self.target_release_id, Unset):
            target_release_id = str(self.target_release_id)

        before: dict[str, Any] | Unset = UNSET
        if not isinstance(self.before, Unset):
            before = self.before.to_dict()

        after: dict[str, Any] | Unset = UNSET
        if not isinstance(self.after, Unset):
            after = self.after.to_dict()

        snapshot: dict[str, Any] | Unset = UNSET
        if not isinstance(self.snapshot, Unset):
            snapshot = self.snapshot.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "promotion_id": promotion_id,
                "project_id": project_id,
                "project": project,
                "environment_id": environment_id,
                "environment": environment,
                "from_environment": from_environment,
                "scope": scope,
                "checked_at": checked_at,
                "sources": sources,
                "events": events,
            }
        )
        if database_id is not UNSET:
            field_dict["database_id"] = database_id
        if previous_release_id is not UNSET:
            field_dict["previous_release_id"] = previous_release_id
        if target_release_id is not UNSET:
            field_dict["target_release_id"] = target_release_id
        if before is not UNSET:
            field_dict["before"] = before
        if after is not UNSET:
            field_dict["after"] = after
        if snapshot is not UNSET:
            field_dict["snapshot"] = snapshot

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_timeline_event import PostgresPromotionTimelineEvent
        from ..models.postgres_promotion_timeline_snapshot import PostgresPromotionTimelineSnapshot
        from ..models.postgres_promotion_timeline_sources import PostgresPromotionTimelineSources
        from ..models.postgres_promotion_timeline_window import PostgresPromotionTimelineWindow

        d = dict(src_dict)
        promotion_id = UUID(d.pop("promotion_id"))

        project_id = UUID(d.pop("project_id"))

        project = d.pop("project")

        environment_id = UUID(d.pop("environment_id"))

        environment = d.pop("environment")

        from_environment = d.pop("from_environment")

        scope = check_postgres_promotion_timeline_scope(d.pop("scope"))

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        sources = PostgresPromotionTimelineSources.from_dict(d.pop("sources"))

        events = []
        _events = d.pop("events")
        for events_item_data in _events:
            events_item = PostgresPromotionTimelineEvent.from_dict(events_item_data)

            events.append(events_item)

        _database_id = d.pop("database_id", UNSET)
        database_id: UUID | Unset
        if isinstance(_database_id, Unset):
            database_id = UNSET
        else:
            database_id = UUID(_database_id)

        _previous_release_id = d.pop("previous_release_id", UNSET)
        previous_release_id: UUID | Unset
        if isinstance(_previous_release_id, Unset):
            previous_release_id = UNSET
        else:
            previous_release_id = UUID(_previous_release_id)

        _target_release_id = d.pop("target_release_id", UNSET)
        target_release_id: UUID | Unset
        if isinstance(_target_release_id, Unset):
            target_release_id = UNSET
        else:
            target_release_id = UUID(_target_release_id)

        _before = d.pop("before", UNSET)
        before: PostgresPromotionTimelineWindow | Unset
        if isinstance(_before, Unset):
            before = UNSET
        else:
            before = PostgresPromotionTimelineWindow.from_dict(_before)

        _after = d.pop("after", UNSET)
        after: PostgresPromotionTimelineWindow | Unset
        if isinstance(_after, Unset):
            after = UNSET
        else:
            after = PostgresPromotionTimelineWindow.from_dict(_after)

        _snapshot = d.pop("snapshot", UNSET)
        snapshot: PostgresPromotionTimelineSnapshot | Unset
        if isinstance(_snapshot, Unset):
            snapshot = UNSET
        else:
            snapshot = PostgresPromotionTimelineSnapshot.from_dict(_snapshot)

        postgres_promotion_timeline = cls(
            promotion_id=promotion_id,
            project_id=project_id,
            project=project,
            environment_id=environment_id,
            environment=environment,
            from_environment=from_environment,
            scope=scope,
            checked_at=checked_at,
            sources=sources,
            events=events,
            database_id=database_id,
            previous_release_id=previous_release_id,
            target_release_id=target_release_id,
            before=before,
            after=after,
            snapshot=snapshot,
        )

        postgres_promotion_timeline.additional_properties = d
        return postgres_promotion_timeline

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
