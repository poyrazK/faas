from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.issue_browser_activity import IssueBrowserActivity
    from ..models.issue_browser_event_tags import IssueBrowserEventTags


T = TypeVar("T", bound="IssueBrowserEvent")


@_attrs_define
class IssueBrowserEvent:
    """One error of a web page."""

    event_id: UUID
    occurred_at: datetime.datetime
    exception_type: str
    message: str
    stack_trace: str | Unset = UNSET
    page: str | Unset = UNSET
    """Path of the page; a query string or fragment is removed."""
    deployment_id: UUID | Unset = UNSET
    """The app's deployment that built the page."""
    user_id: str | Unset = UNSET
    """Opaque ID of your user, kept to 128 bytes."""
    tags: IssueBrowserEventTags | Unset = UNSET
    """The same allowed keys as an issue event."""
    activity: list[IssueBrowserActivity] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_id = str(self.event_id)

        occurred_at = self.occurred_at.isoformat()

        exception_type = self.exception_type

        message = self.message

        stack_trace = self.stack_trace

        page = self.page

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        user_id = self.user_id

        tags: dict[str, Any] | Unset = UNSET
        if not isinstance(self.tags, Unset):
            tags = self.tags.to_dict()

        activity: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.activity, Unset):
            activity = []
            for activity_item_data in self.activity:
                activity_item = activity_item_data.to_dict()
                activity.append(activity_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_id": event_id,
                "occurred_at": occurred_at,
                "exception_type": exception_type,
                "message": message,
            }
        )
        if stack_trace is not UNSET:
            field_dict["stack_trace"] = stack_trace
        if page is not UNSET:
            field_dict["page"] = page
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if user_id is not UNSET:
            field_dict["user_id"] = user_id
        if tags is not UNSET:
            field_dict["tags"] = tags
        if activity is not UNSET:
            field_dict["activity"] = activity

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.issue_browser_activity import IssueBrowserActivity
        from ..models.issue_browser_event_tags import IssueBrowserEventTags

        d = dict(src_dict)
        event_id = UUID(d.pop("event_id"))

        occurred_at = datetime.datetime.fromisoformat(d.pop("occurred_at"))

        exception_type = d.pop("exception_type")

        message = d.pop("message")

        stack_trace = d.pop("stack_trace", UNSET)

        page = d.pop("page", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        user_id = d.pop("user_id", UNSET)

        _tags = d.pop("tags", UNSET)
        tags: IssueBrowserEventTags | Unset
        if isinstance(_tags, Unset):
            tags = UNSET
        else:
            tags = IssueBrowserEventTags.from_dict(_tags)

        _activity = d.pop("activity", UNSET)
        activity: list[IssueBrowserActivity] | Unset = UNSET
        if _activity is not UNSET:
            activity = []
            for activity_item_data in _activity:
                activity_item = IssueBrowserActivity.from_dict(activity_item_data)

                activity.append(activity_item)

        issue_browser_event = cls(
            event_id=event_id,
            occurred_at=occurred_at,
            exception_type=exception_type,
            message=message,
            stack_trace=stack_trace,
            page=page,
            deployment_id=deployment_id,
            user_id=user_id,
            tags=tags,
            activity=activity,
        )

        issue_browser_event.additional_properties = d
        return issue_browser_event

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
